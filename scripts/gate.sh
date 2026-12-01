#!/usr/bin/env bash
# Merge gate. Every stage must pass; the table at the end is the evidence.
# Rules: no external deps, no `pkill -f`, every stage is time-bounded.
#
# The stages are grouped into lanes that run at the same time. Every lane owns its
# own server (an ephemeral port), its own temp data directory and its own browser
# profile, so the only thing they share is the read-only tree and bin/regicide,
# which the preflight builds before any lane starts.
#
#   ./scripts/gate.sh                 every stage, lanes in parallel
#   GATE_FAST=1 ./scripts/gate.sh     the fast lane only; browser stages are SKIP rows
#   ./scripts/gate.sh --only <text>   stages whose name contains <text>; the rest are SKIP
#   ./scripts/gate.sh --repeat 5      the whole gate five times; non-zero if any run fails
#   ./scripts/gate.sh --load [n]      run a CPU load of n busy processes (default: half the cores)
#   ./scripts/gate.sh --self-test     check argument parsing only; no stage runs
#
# --only is repeatable and a comma-separated value means the same thing:
#   --only gofmt --only "js unit tests"   ==   --only gofmt,"js unit tests"
# A stage is asked for if ANY entry contains-matches its name; one stage matching two
# entries still runs once. An empty entry (`--only ""`, `--only a,,b`, a trailing
# comma) is an error: the flag used to keep only its last value, and a stage that was
# silently not run is worse than one that refuses.
#
# The preflight (gofmt, vet, build) always runs: the lanes need bin/regicide, so a
# `--only` run that skips the build would fail for the wrong reason.
#
# LOAD-BEARING: --help stops at the marker below; keep it directly above the `set`
# line, and do not edit or duplicate its text. usage_text() fails loudly if it goes.
# >>> usage ends here
set -uo pipefail
# The path this script was invoked by, resolved before the cd. --repeat re-execs it, and
# "$0" is relative to the caller's cwd: invoked as `1.1.1/scripts/gate.sh` from the
# project root, the naive re-exec looked for `1.1.1/1.1.1/scripts/gate.sh` and reported a
# failure without running a gate. BASH_SOURCE is the file, not the interpreter.
# readlink -f resolves the whole path, a symlink included: resolving only the directory
# sent a symlinked invocation's cd to the symlink's own directory, and the preflight then
# found no src/.
SELF="$(readlink -f -- "${BASH_SOURCE[0]}")"
SELF_DIR="$(dirname -- "$SELF")"
cd "$SELF_DIR/.."
export GO111MODULE=off GOPATH="$PWD"

START=$SECONDS
PASS=0; FAIL=0; SKIP=0

# Every run leaves a record. A failure nobody watched used to be unattributable - three
# times in one release the lane name was lost - which makes a flake ledger depend on someone
# having scrolled at the right moment (docs/FLAKES.md). The record is written from the stage
# rows at the end rather than by teeing the streams: tee merges and delays stdout/stderr,
# which the gate's own --self-test asserts on separately, and it caught exactly that.
GATE_LOG=""
if [ "${GATE_NO_LOG:-0}" != "1" ]; then
  GATE_LOG_DIR="${GATE_LOG_DIR:-$PWD/.run/gate}"
  if mkdir -p "$GATE_LOG_DIR" 2>/dev/null; then
    GATE_LOG="$GATE_LOG_DIR/gate-$(date -u +%Y%m%dT%H%M%SZ)-$$.log"
  fi
fi
declare -a ROWS
LANE_DIR=$(mktemp -d)
trap 'rm -rf "$LANE_DIR"' EXIT

# ---------------------------------------------------------------------------
# arguments
# ---------------------------------------------------------------------------
ONLY_ENTRIES=()  # --only <substring>, repeatable: record a SKIP row for every other stage
REPEAT=1         # --repeat <n>: re-exec this script n times, fail if any run fails
LOAD=0           # --load [n]: busy processes to run alongside, 0 = none

usage_text() {
  # Line 2 through the load-bearing marker above `set`, and nothing after it. The old
  # anchor was the literal `set -uo pipefail` line: a different flag, spacing, or
  # trailing comment there dumped the whole script into --help. SELF is absolute
  # (resolved before the cd), so --help works from any caller's cwd.
  # Non-zero status when the marker is gone. END runs after `exit`, so `seen` is still
  # set by the marker match: without it a deleted marker matched nothing, awk printed
  # all 800-odd lines, and --help looked like a success.
  awk 'NR == 1 { next }
       /^# >>> usage ends here$/ { seen = 1; exit }
       { print }
       END { exit !seen }' "$SELF"
}

usage_and_exit() { # code
  # Print the usage block only. A missing marker means this script cannot describe
  # itself: say so in one line and fail, rather than printing the source as usage.
  local usage
  usage=$(usage_text) || {
    printf '%s\n' 'gate: the "# >>> usage ends here" marker is missing; refusing to print the whole script as --help' >&2
    exit 1
  }
  # pipefail is on: a failing sed now fails --help instead of printing nothing and
  # exiting 0 (the silent-help class R8 found one layer down from the marker).
  printf '%s\n' "$usage" | sed 's/^# \{0,1\}//' || {
    printf '%s\n' 'gate: --help formatting failed' >&2
    exit 1
  }
  exit "$1"
}

# only_matches: does this table name answer any --only entry? Any entry is enough. The
# filters only ever turn a row into a SKIP, so a stage two entries both match runs once.
only_matches() { # table-name
  [ "${#ONLY_ENTRIES[@]}" -gt 0 ] || return 0
  local entry
  for entry in "${ONLY_ENTRIES[@]}"; do
    [[ "${1,,}" == *"${entry,,}"* ]] && return 0
  done
  return 1
}

# only_label: what was asked, for the SKIP note and the no-match error: `--only a,b`.
only_label() {
  local IFS=,
  printf '%s' "${ONLY_ENTRIES[*]}"
}

# add_only_entries: one entry, or a comma-separated list of them. Each --only appends:
# the single variable this used to assign kept only the last flag, and
# `--only gofmt --only "js unit tests"` ran the second and skipped the first in silence.
add_only_entries() { # value
  local rest="$1" part more
  while :; do
    if [[ "$rest" == *,* ]]; then part="${rest%%,*}"; rest="${rest#*,}"; more=1
    else part="$rest"; rest=""; more=0; fi
    # Trim, so `--only " gofmt, js unit tests "` names the stages it looks like it names.
    part="${part#"${part%%[![:space:]]*}"}"
    part="${part%"${part##*[![:space:]]}"}"
    if [ -z "$part" ]; then
      printf '%s\n' '--only has an empty stage name: --only "" and a stray comma name no stage' >&2
      exit 2
    fi
    ONLY_ENTRIES+=("$part")
    [ "$more" -eq 1 ] || break
  done
}

# parse_args: the one parser, used by both the CLI and --self-test. The self-test runs
# it in subshells, so add_only_entries' `exit 2` is the real CLI status, not a mock.
parse_args() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --only)
        [ $# -ge 2 ] || { printf '%s\n' '--only needs a stage name (or part of one)' >&2; exit 2; }
        add_only_entries "$2"; shift 2 ;;
      --repeat)
        [ $# -ge 2 ] || { printf '%s\n' '--repeat needs a count' >&2; exit 2; }
        REPEAT="$2"; shift 2 ;;
      --load)
        if [ $# -ge 2 ] && [[ "$2" =~ ^[0-9]+$ ]]; then LOAD="$2"; shift 2; else LOAD=$(( $(nproc) / 2 )); shift; fi
        [ "$LOAD" -ge 1 ] || LOAD=1 ;;
      -h|--help) usage_and_exit 0 ;;
      --self-test) self_test ;;
      *) printf 'unknown argument: %s\n' "$1" >&2; usage_and_exit 2 ;;
    esac
  done
}

# self_test: parse only — no preflight, no lane, no stage. Each case names itself when
# it fails; the one-line result names every case that ran.
self_test() {
  local cases=0 failures=0 got list
  local status lines err out help_text broken_dir broken shim_dir
  local -a names=()
  expect() { # name expected actual
    local case_name="$1" want="$2" got="$3"
    cases=$((cases+1))
    names+=("$case_name")
    if [ "$want" != "$got" ]; then
      printf 'self-test: FAIL %s: got %q, expected %q\n' "$case_name" "$got" "$want" >&2
      failures=$((failures+1))
    fi
  }
  contains() { # text needle -> yes|no
    case "$1" in *"$2"*) printf yes ;; *) printf no ;; esac
  }
  # check_exit: the status AND the diagnostic. A bare "exits 2" does not discriminate —
  # parse_args exits 2 for an unknown flag too, so all four --only cases still passed
  # if --only had stopped being recognised. The message is what names the reason.
  check_exit() { # name expected-status expected-message args...
    local case_name="$1" want="$2" want_msg="$3"; shift 3
    local err status said
    err=$( ( parse_args "$@" ) 2>&1 >/dev/null ); status=$?
    said=$(contains "$err" "$want_msg")
    # One case per name: a failed match reports the stderr that was actually produced.
    if [ "$said" = yes ]; then got="$status|$want_msg"; else got="$status|$err"; fi
    expect "$case_name" "$want|$want_msg" "$got"
  }
  # parse_state / match_state parse from a fresh state in a subshell and report what
  # the parser left behind, so cases cannot leak entries into one another.
  parse_state() { # args... -> count|label|repeat
    ONLY_ENTRIES=(); REPEAT=1; LOAD=0
    parse_args "$@"
    printf '%s|%s|%s' "${#ONLY_ENTRIES[@]}" "$(only_label)" "$REPEAT"
  }
  match_state() { # table-name args... -> yes|no
    local table="$1"; shift
    ONLY_ENTRIES=(); REPEAT=1; LOAD=0
    parse_args "$@"
    if only_matches "$table"; then printf yes; else printf no; fi
  }
  load_state() { # args... -> load=<n> | exit=<status>
    ( LOAD=0
      if parse_args "$@" >/dev/null 2>&1; then printf 'load=%s' "$LOAD"
      else printf 'exit=%s' "$?"; fi )
  }

  check_exit 'empty --only exits 2' 2 'empty stage name' --only ""
  check_exit 'whitespace-only --only exits 2' 2 'empty stage name' --only '  '
  check_exit 'empty entry in a comma list exits 2' 2 'empty stage name' --only 'a,,b'
  check_exit 'comma-only --only exits 2' 2 'empty stage name' --only ','
  check_exit 'an unknown argument exits 2' 2 'unknown argument' --bogus
  check_exit 'a non-numeric --load value exits 2' 2 'unknown argument' --load abc

  got=$(parse_state --only a,b)
  expect '--only a,b gives two entries labeled a,b' '2|a,b|1' "$got"
  got=$(parse_state --only a --only b)
  expect 'two --only flags give two entries' '2|a,b|1' "$got"
  got=$(parse_state --only ' gofmt , js unit tests ')
  expect 'entries are trimmed, and the label keeps them comma-separated' '2|gofmt,js unit tests|1' "$got"

  got=$(match_state gofmt --only fmt)
  expect 'only_matches accepts a substring' yes "$got"
  got=$(match_state 'go vet' --only fmt)
  expect 'only_matches rejects a non-substring' no "$got"
  got=$(ONLY_ENTRIES=(); if only_matches 'any stage'; then printf yes; else printf no; fi)
  expect 'only_matches accepts every name with no entries' yes "$got"

  got=$(parse_state --repeat 5)
  expect '--repeat passes its count through' '0||5' "$got"

  got=$(load_state --load 3)
  expect '--load 3 sets the value' 'load=3' "$got"
  got=$(load_state --load)
  case "$got" in load=[1-9]*) got=yes ;; *) got=no ;; esac
  expect 'a bare --load still picks at least one busy process' yes "$got"

  # The help cases run the script, because the mechanism under test is what a run of
  # the script does: the marker is what keeps --help off the other 800 lines.
  help_text=$("$SELF" --help); status=$?
  expect '--help exits 0' 0 "$status"
  expect '--help keeps the heading' yes "$(contains "$help_text" 'Merge gate.')"
  expect '--help stops before the set line' no "$(contains "$help_text" 'set -uo pipefail')"
  lines=$(printf '%s\n' "$help_text" | wc -l)
  if [ "$lines" -lt 60 ]; then got=under; else got=over; fi
  expect '--help is under 60 lines, not a whole-script dump' under "$got"

  # A copy with the marker stripped, run for real: the failure that used to be silent
  # is the one thing the self-test has to see. bash, not exec: a noexec temp dir.
  broken_dir=$(mktemp -d)
  broken="$broken_dir/gate.sh"
  sed '/^# >>> usage ends here$/d' "$SELF" > "$broken"
  bash "$broken" --help > "$broken_dir/out" 2> "$broken_dir/err"; status=$?
  expect 'a deleted usage marker exits 1' 1 "$status"
  if [ -s "$broken_dir/out" ]; then out=dump; else out=none; fi
  expect 'a deleted usage marker prints no usage at all' none "$out"
  err=$(cat "$broken_dir/err")
  expect 'a deleted usage marker names the missing marker' yes "$(contains "$err" 'marker is missing')"
  # Count the file, not $(cat): command substitution strips trailing newlines, so
  # a diagnostic with extra blank lines still counted as one (R9).
  lines=$(wc -l < "$broken_dir/err")
  expect 'a deleted usage marker prints one diagnostic line' 1 "$lines"
  rm -rf "$broken_dir"

  # A failing sed is the hole the heading case above does not cover: a sed that prints
  # nothing is caught by it, but only a sed that exits non-zero needs the pipefail guard
  # around the formatter, and nothing broke a sed before this case. The shim shadows sed
  # for the one command, so the self-test's own sed calls still use the real one.
  shim_dir=$(mktemp -d)
  printf '%s\n' '#!/bin/sh' 'exit 3' > "$shim_dir/sed"
  chmod +x "$shim_dir/sed"
  PATH="$shim_dir:$PATH" "$SELF" --help > "$shim_dir/out" 2> "$shim_dir/err"; status=$?
  err=$(cat "$shim_dir/err")
  expect 'a failing sed makes --help exit 1 and name the formatting failure' '1|yes' \
    "$status|$(contains "$err" '--help formatting failed')"
  rm -rf "$shim_dir"

  if [ "$failures" -eq 0 ]; then
    printf -v list '%s; ' "${names[@]}"
    printf 'self-test: PASS (%d cases: %s)\n' "$cases" "${list%; }"
    exit 0
  fi
  printf 'self-test: FAIL (%d of %d cases failed)\n' "$failures" "$cases" >&2
  exit 1
}

parse_args "$@"

# Validate --repeat before the arithmetic test uses it: "abc -gt 1" errors and the
# conditional silently falls through, so a typo would run the gate once and look fine.
[[ "$REPEAT" =~ ^[0-9]+$ ]] && [ "$REPEAT" -ge 1 ] || { printf '%s\n' '--repeat needs a whole number of runs, 1 or more' >&2; exit 2; }

# A repeat is the same script, one run per child, so a child can never re-enter the
# loop: GATE_REPEAT_CHILD marks it. The children run sequentially on purpose — two
# gates at once would test the machine, not the tree.
if [ "$REPEAT" -gt 1 ] && [ "${GATE_REPEAT_CHILD:-0}" != "1" ]; then
  [ "$REPEAT" -le 20 ] || { printf '%s\n' '--repeat is capped at 20' >&2; exit 2; }
  rc=0
  for i in $(seq 1 "$REPEAT"); do
    printf '\n===== run %d of %d =====\n' "$i" "$REPEAT"
    args=()
    # One flag per entry, so the child splits nothing it was not given.
    for only_entry in "${ONLY_ENTRIES[@]}"; do args+=(--only "$only_entry"); done
    [ "$LOAD" -gt 0 ] && args+=(--load "$LOAD")
    GATE_REPEAT_CHILD=1 "$SELF" "${args[@]}" || rc=1
  done
  [ "$rc" -eq 0 ] && printf '\n%d of %d runs passed\n' "$REPEAT" "$REPEAT" || printf '\n%d runs: at least one failed\n' "$REPEAT"
  exit "$rc"
fi

# The load is started before the first lane and stopped on every exit path. It exists
# to make a timing flake reproducible on demand; a stage that times out under it is a
# finding about that stage's budget, not about the machine.
LOAD_PIDS=()
start_load() {
  [ "$LOAD" -gt 0 ] || return 0
  printf 'load: %d busy process(es)\n' "$LOAD"
  local i
  for ((i = 0; i < LOAD; i++)); do
    ( while :; do :; done ) &
    LOAD_PIDS+=("$!")
  done
}
stop_load() {
  [ "${#LOAD_PIDS[@]}" -gt 0 ] || return 0
  local p
  for p in "${LOAD_PIDS[@]}"; do kill "$p" 2>/dev/null; done
  for p in "${LOAD_PIDS[@]}"; do wait "$p" 2>/dev/null; done
  LOAD_PIDS=()
}
trap 'rm -rf "$LANE_DIR"; stop_load' EXIT
start_load

# record appends one table row. Inside a lane, GATE_LANE_FILE sends it to that
# lane's own file: a subshell cannot write the parent's array.
record() { # name status duration note
  local row
  # --only is enforced here as well as in stage(): record() is the single funnel every
  # row passes through, including the custom lane stages that never call stage(). A row
  # whose name does not match is still reported, as SKIP, so the table keeps listing
  # EXPECTED_STAGES rows whatever was asked for.
  if ! only_matches "$1"; then
    set -- "$1" SKIP 0 "--only $(only_label)"
  fi
  row="$(printf '%-26s %-6s %6ss  %s' "$1" "$2" "$3" "$4")"
  if [ -n "${GATE_LANE_FILE:-}" ]; then
    # Status first, so the parent counts without parsing the padded row.
    printf '%s\t%s\n' "$2" "$row" >>"$GATE_LANE_FILE"
    return
  fi
  ROWS+=("$row")
  case "$2" in
    PASS) PASS=$((PASS+1)) ;;
    SKIP) SKIP=$((SKIP+1)) ;;
    *)    FAIL=$((FAIL+1)) ;;
  esac
}

stage() { # name timeout_seconds command...
  local name="$1" tmo="$2"; shift 2
  # --only records a SKIP row instead of running, so the table still lists every stage
  # and EXPECTED_STAGES keeps meaning "no lane died".
  if ! only_matches "$name"; then
    record "$name" SKIP 0 "--only $(only_label)"
    return 0
  fi
  local start=$SECONDS out
  out=$(timeout "$tmo" "$@" 2>&1); local rc=$?
  local dur=$((SECONDS-start))
  if [ $rc -eq 0 ]; then record "$name" PASS "$dur" "";
  else
    # The tail alone loses the diagnosis: `go test -race` prints the failing test first and
    # per-package coverage lines last, so a real failure was reported as a coverage summary.
    # Prefer the first failure-shaped line, and fall back to the tail when there is none.
    #
    # `ok ` used to be in this alternation, which defeated the whole point: a successful
    # package line matched before any failure line, so a red lane's note listed healthy
    # packages and four flakes in one release were recorded with useless notes. Never match
    # an `ok ` line as evidence of a failure.
    local note
    note=$(printf '%s' "$out" | grep -E '^ *(--- FAIL|FAIL)|DATA RACE|^panic:|^[a-z0-9_/.-]+\.go:[0-9]+:' | head -3 | tr '\n' ' ')
    [ -z "$note" ] && note=$(printf '%s' "$out" | tail -3 | tr '\n' ' ')
    record "$name" FAIL "$dur" "$note"
  fi
  return $rc
}

skip_stage() { # name why
  record "$1" SKIP 0 "$2"
}

# only_skip returns 0 after recording a SKIP row when --only does not match this
# stage's table name. The custom lane stages call it on their first line, so a --only
# run does not spend its time on work nobody asked for.
only_skip() { # table-name
  [ "${#ONLY_ENTRIES[@]}" -gt 0 ] || return 1
  only_matches "$1" && return 1
  record "$1" SKIP 0 "--only $(only_label)"
  return 0
}

# ---------------------------------------------------------------------------
# fast lane: tests, bench, assets. Nothing here needs a browser; the three
# preflight stages (gofmt, vet, build) run before the lanes start.
# ---------------------------------------------------------------------------
lane_fast() {
  # -count=1 is load-bearing: without it Go serves a cached PASS, and a stage that reports PASS
  # from cache is not fresh evidence. A cached green hid whether the -race lane had really run
  # during 1.1.2's flake chase (Group 0 #12b), so the cache is disabled here.
  stage "go test -race"    240 bash -c 'go test -race -count=1 -cover ./src/...'

  # engine coverage >= 90% (skipped while the engine package does not exist yet)
  if [ -d src/regicide/engine ]; then
    stage "engine coverage" 120 bash -c 'go test -coverprofile=/tmp/regicide-cover.out ./src/regicide/engine >/dev/null && \
      pct=$(go tool cover -func=/tmp/regicide-cover.out | awk "/^total:/ {print \$3}" | tr -d "%") && \
      echo "engine coverage ${pct}%" && awk -v p="$pct" "BEGIN{exit !(p+0>=90)}"'
  else
    record "engine coverage" SKIP 0 "no engine package yet"
  fi

  # ES modules, parsed as modules: `node --check` treats a file as a script, and an
  # edit that left an orphan `catch` passed script-mode and failed in the browser.
  stage "js module syntax"  60 bash -c 'for f in src/regicide/server/web/*.js; do
      node --input-type=module --check < "$f" >/dev/null || { echo "$f"; exit 1; }
    done'
  # The bot's quality is a number, so a policy regression is a red gate rather than a
  # surprise in a game. The stage runs the SHIPPED policy (`bot.DefaultPolicy()` =
  # human-engine), not the greedy baseline: a floor on greedy let a regression ship.
  # 200 three-seat games take well under a second; the floor is well below the
  # measured 25-34% on this prefix. -strict fails on any action the rules refused, so a
  # policy that only looks correct because the bench substituted for it is caught here.
  stage "bot bench"        120 bash -c 'go build -o bin/coopbench regicide/cmd/coopbench && \
    ./bin/coopbench -n 200 -seats 3 -policy human-engine -strict > /tmp/coopbench.txt && \
    cat /tmp/coopbench.txt && \
    awk "/royals cleared/ { r=\$3+0; seenR=1 } /^  wins/ { w=\$2+0; seenW=1 } /substitutions/ { s=\$2+0; seenS=1 } END { if (!seenR || !seenW || !seenS || r < 9.0 || w < 18.0 || s != 0) exit 1 }" /tmp/coopbench.txt'
  # Solo was never benched before 0.9.10, which is how a policy that asks for an illegal
  # action at one seat shipped: solo opens step 4 with the Jester flip window, where the
  # only legal move is FlipJester. The numbers are a floor, not a target: the point of the
  # stage is that the run is strict and finishes.
  stage "bot bench solo"   120 bash -c 'go build -o bin/coopbench regicide/cmd/coopbench && \
    ./bin/coopbench -n 200 -seats 1 -policy human-engine -strict -seed BENCHSOLO > /tmp/coopbench-solo.txt && \
    cat /tmp/coopbench-solo.txt && \
    awk "/royals cleared/ { r=\$3+0; seenR=1 } /substitutions/ { s=\$2+0; seenS=1 } END { if (!seenR || !seenS || r < 7.0 || s != 0) exit 1 }" /tmp/coopbench-solo.txt'
  # The shipped policy is the one thing the gate must never let regress quietly. 1.0.0 has
  # no ladder, so this stage measures the bot a player actually gets. The floor sits far
  # below the measured 41.5 % (2000 games) because 200 games carry about +/-6.8 points.
  stage "bot shipped bench" 180 bash -c 'go build -o bin/coopbench regicide/cmd/coopbench && \
    ./bin/coopbench -n 200 -seats 3 -policy human-coop -strict -seed SHIPPEDGATE > /tmp/shipped3.txt && \
    ./bin/coopbench -n 200 -seats 4 -policy human-coop -strict -seed SHIPPEDGATE4 > /tmp/shipped4.txt && \
    ./bin/coopbench -n 200 -seats 1 -policy human-coop -strict -seed SHIPPEDGATE1 > /tmp/shipped1.txt && \
    cat /tmp/shipped3.txt /tmp/shipped4.txt /tmp/shipped1.txt && \
    python3 tools/bench/shippedfloor.py 3:/tmp/shipped3.txt 4:/tmp/shipped4.txt 1:/tmp/shipped1.txt'
  # Baseline regression: the recorded reference is docs/bench/baseline.json. The floor is
  # deliberately loose, because 200 games carry a +/-4.4 point interval and this stage is
  # a tripwire for a real regression, not a tuning instrument.
  stage "bot baseline"     180 bash -c 'go build -o bin/coopbench regicide/cmd/coopbench && \
    ./bin/coopbench -n 200 -seats 4 -policy human-engine -strict -seed BASELINEGATE -json /tmp/bench4.json > /dev/null && \
    ./bin/coopbench -n 200 -seats 1 -policy human-engine -strict -seed BASELINEGATE1 -json /tmp/bench1.json > /dev/null && \
    python3 tools/bench/gate.py docs/bench/baseline.json /tmp/bench4.json /tmp/bench1.json'
  # pipefail matters here: without it the pipeline reports tail's status and a failing
  # test is a green stage. The nested shell does not inherit the gate's shell options.
  stage "js unit tests"     90 bash -c 'set -o pipefail; node --test src/test/js/*.test.mjs | tail -4'
  stage "web data files"    60 python3 tools/assets/check_web_data.py
  # --self-test first: a scan that has quietly stopped scanning is worse than no scan,
  # and that is exactly what happened once (it exited 0 while checking nothing).
  stage "i18n literals"       20 bash -c 'python3 tools/assets/check_i18n_literals.py --self-test && python3 tools/assets/check_i18n_literals.py' 
  stage "official assets"  120 python3 tools/assets/build_official.py --check
  stage "simple assets"    120 python3 tools/assets/build_gfx_themes.py --check
  stage "casino backs"     120 python3 tools/assets/build_casino_backs.py --check
  stage "8bit assets"      120 python3 tools/assets/build_8bit_theme.py --check
  stage "pokemon assets"   120 python3 tools/assets/build_pokemon.py --check
  stage "theme registry"    60 python3 tools/assets/build_theme_registry.py --check
  stage "credits provenance" 60 tools/assets/check_credits.sh
  stage "rules coverage"     60 tools/assets/check_rules_coverage.sh
}

# ---------------------------------------------------------------------------
# ui lane: boot the binary on a free port, drive it with headless chromium.
# ---------------------------------------------------------------------------
# smoke_dump_note names what a `--dump-dom` run that carried no `"pass":true` actually
# returned. A note that stopped at the colon ("harness failed at 360x740:") cost two
# debugging rounds: a page killed before it wrote #result prints nothing, and nothing is
# not the same finding as a failing check. So each shape says which one it is.
# The byte count and the log tail are diagnostics, not verdicts: the verdict stays the grep.
smoke_dump_note() { # dom server-log
  local dom="$1" log="$2" bytes el inner names err tail_line
  bytes=$(printf '%s' "$dom" | wc -c | tr -d ' ')
  # A written result carries its failing checks; keep naming them, as the note always did.
  names=$(printf '%s' "$dom" | grep -o '"name":"[^"]*","ok":false' | head -3 | tr '\n' ' ')
  if [ -n "$names" ]; then
    printf 'harness failed: %s' "$names"
    return 0
  fi
  # #result is unhidden and filled by finishSmoke, so an absent or still-empty element
  # means the page was killed before it wrote anything — the empty note this replaces.
  el=$(printf '%s' "$dom" | grep -o '<div id="result"[^>]*>[^<]*</div>' | head -1)
  inner=${el#*>}; inner=${inner%</div>}
  if [ -z "$inner" ]; then
    printf 'no result in the DOM (dump %s bytes)' "$bytes"
    tail_line=$( [ -f "$log" ] && tail -1 "$log" )
    [ -n "$tail_line" ] && printf '; server log: %s' "$tail_line"
    return 0
  fi
  # The runner's own catch writes {"pass":false,"error":...}: a thrown smoke, not one
  # whose checks disagree, and the error text is the only thing that names it.
  err=$(printf '%s' "$dom" | grep -o '"error":"[^"]*"' | head -1)
  if [ -n "$err" ]; then
    printf 'result present but no pass flag; %s' "$err"
  else
    printf 'result present but no pass flag'
  fi
}

ui_stage() {
  only_skip "ui smoke (2 viewports)" && return
  local start=$SECONDS
  if ! command -v chromium >/dev/null; then
    record "ui smoke (2 viewports)" SKIP 0 "chromium not installed"; return
  fi
  local port tmp pid ok=0 note=""
  port=$(python3 - <<'PY'
import socket
s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()
PY
)
  tmp=$(mktemp -d)
  ./bin/regicide -addr "127.0.0.1:$port" -data "$tmp" >"$tmp/server.log" 2>&1 &
  pid=$!
  trap 'kill "${pid:-}" 2>/dev/null; rm -rf "${tmp:-}"' RETURN

  for _ in $(seq 1 50); do
    if curl -fsS "http://127.0.0.1:$port/api/health" >/dev/null 2>&1; then ok=1; break; fi
    sleep 0.1
  done
  if [ $ok -eq 0 ]; then
    record "ui smoke (2 viewports)" FAIL $((SECONDS-start)) "server did not answer /api/health"
    kill "$pid" 2>/dev/null; rm -rf "$tmp"; return
  fi

  local shots="artifacts/screens"; mkdir -p "$shots"
  local vp name dom fails=0
  for vp in "360,740" "390,844" "1440,900"; do
    name=$(echo "$vp" | tr ',' 'x')
    # The virtual-time ceiling, not a delay: it only has to exceed what the page's awaited timers consume.
    # 18 s was enough until the bot-watch guard added its 1400 ms poll wait beside the existing 1400 ms repair
    # wait and the 150 ms nav-sheet wait. The ceiling is raised anyway, so a slower machine does not read as a
    # harness failure; the waits themselves stay as short as each check honestly needs.
    # The wall-clock ceiling is 120 s, not the virtual budget: the smoke's own virtual budget is 24 s, but the
    # page still has to be SCHEDULED through it on a box running five lanes, and a 60 s kill under that
    # contention is a harness timeout that reads as a product failure. This dump is the only call raised —
    # the screenshot below renders a static page and shares no part of the failure mode.
    dom=$(timeout 120 chromium --headless=new --no-sandbox --disable-gpu --hide-scrollbars \
      --user-data-dir="$tmp/chrome-$name" --virtual-time-budget=24000 --window-size="$vp" \
      --dump-dom "http://127.0.0.1:$port/?test=smoke" 2>/dev/null)
    if ! printf '%s' "$dom" | grep -q '"pass":true'; then
      fails=$((fails+1))
      note="harness failed at ${name}: $(smoke_dump_note "$dom" "$tmp/server.log")"
    fi
    timeout 60 chromium --headless=new --no-sandbox --disable-gpu --hide-scrollbars \
      --user-data-dir="$tmp/shots-$name" --virtual-time-budget=6000 --window-size="$vp" \
      --screenshot="$shots/$name.png" "http://127.0.0.1:$port/" >/dev/null 2>&1 \
      || note="$note screenshot ${name} failed"
  done

  kill "$pid" 2>/dev/null
  rm -rf "$tmp"
  local dur=$((SECONDS-start))
  # Merge rule 3 cites the screenshots, so a missing file is a failure, not a note.
  for name in 360x740 390x844 1440x900; do
    [ -s "$shots/$name.png" ] || { fails=$((fails+1)); note="$note missing $name.png"; }
  done
  if [ $fails -eq 0 ]; then record "ui smoke (2 viewports)" PASS "$dur" "screens in $shots"
  else record "ui smoke (2 viewports)" FAIL "$dur" "$note"; fi
}

# ---- exact kill (C4/C6): the browser proof the Phase C campaign could not force.
# Seed `EXACTKILL-0` opens on the Jack of Spades (20 health) with 10C in hand; clubs
# double to exactly 20. The script drives the real menu, hand and Play button.
exact_kill_stage() {
  only_skip "exact kill (C4/C6)" && return
  local start=$SECONDS
  if ! command -v chromium >/dev/null; then
    record "exact kill (C4/C6)" SKIP 0 "chromium not installed"; return
  fi
  local out rc
  out=$(timeout 120 node scripts/exact-kill.mjs 2>&1); rc=$?
  local dur=$((SECONDS-start))
  if [ $rc -eq 0 ]; then record "exact kill (C4/C6)" PASS "$dur" "$(printf '%s' "$out" | grep -o '"pass":true' | head -1)"
  else record "exact kill (C4/C6)" FAIL "$dur" "$(printf '%s' "$out" | tail -2 | tr '\n' ' ')"; fi
}

# ---- seat lifecycle: the second playtest's room rules, driven through the client
# functions the buttons call — kick, add a bot, cover a seat and return, leave.
seats_stage() {
  only_skip "seat lifecycle smoke" && return
  local start=$SECONDS
  if ! command -v chromium >/dev/null; then
    record "seat lifecycle smoke" SKIP 0 "chromium not installed"; return
  fi
  local port tmp pid ok=0 dom
  port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')
  tmp=$(mktemp -d)
  ./bin/regicide -addr "127.0.0.1:$port" -data "$tmp" >"$tmp/server.log" 2>&1 &
  pid=$!
  trap 'kill "${pid:-}" 2>/dev/null; rm -rf "${tmp:-}"' RETURN
  for _ in $(seq 1 50); do
    if curl -fsS "http://127.0.0.1:$port/api/health" >/dev/null 2>&1; then ok=1; break; fi
    sleep 0.1
  done
  if [ $ok -eq 0 ]; then
    record "seat lifecycle smoke" FAIL $((SECONDS-start)) "server did not answer /api/health"
    kill "$pid" 2>/dev/null; rm -rf "$tmp"; return
  fi
  dom=$(timeout 90 chromium --headless=new --no-sandbox --disable-gpu --hide-scrollbars \
    --user-data-dir="$tmp/chrome" --virtual-time-budget=20000 --window-size=1440,900 \
    --dump-dom "http://127.0.0.1:$port/?test=seats" 2>/dev/null)
  kill "$pid" 2>/dev/null
  rm -rf "$tmp"
  local dur=$((SECONDS-start))
  if printf '%s' "$dom" | grep -q '"pass":true'; then
    record "seat lifecycle smoke" PASS "$dur" "kick, add bot, cover/return, leave, join replaces"
  else
    record "seat lifecycle smoke" FAIL "$dur" "$(printf '%s' "$dom" | grep -o '"name":"seats[^"]*","ok":false[^}]*' | head -3 | tr '\n' ' ')"
  fi
}

lane_ui() {
  ui_stage
  exact_kill_stage
  seats_stage
  warm_cache_stage
}

# ---------------------------------------------------------------------------
# table lane: the co-op table on both transports, its piles, and the solo board
# geometry baseline (the two modes share one DOM, so a room rule can flatten solo).
# ---------------------------------------------------------------------------
# ---- co-op stage: a real room, two seats, a card played from the DOM (F-1)
# Two transports for one release (T1.5): the stream is the default, the poll path is
# the fallback, and both must play a card.
coop_stage() {
  only_skip "co-op smoke (sse+poll)" && return
  local start=$SECONDS
  if ! command -v chromium >/dev/null; then
    record "co-op smoke (sse+poll)" SKIP 0 "chromium not installed"; return
  fi
  local port tmp pid ok=0 dom fails=0 note="" mode query label
  port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')
  tmp=$(mktemp -d)
  ./bin/regicide -addr "127.0.0.1:$port" -data "$tmp" >"$tmp/server.log" 2>&1 &
  pid=$!
  trap 'kill "${pid:-}" 2>/dev/null; rm -rf "${tmp:-}"' RETURN

  for _ in $(seq 1 50); do
    if curl -fsS "http://127.0.0.1:$port/api/health" >/dev/null 2>&1; then ok=1; break; fi
    sleep 0.1
  done
  if [ $ok -eq 0 ]; then
    record "co-op smoke (sse+poll)" FAIL $((SECONDS-start)) "server did not answer /api/health"
    kill "$pid" 2>/dev/null; rm -rf "$tmp"; return
  fi

  for mode in sse poll; do
    if [ "$mode" = "poll" ]; then query="?test=coop&transport=poll"; else query="?test=coop"; fi
    dom=$(timeout 90 chromium --headless=new --no-sandbox --disable-gpu --hide-scrollbars \
      --user-data-dir="$tmp/chrome-$mode" --virtual-time-budget=25000 --window-size=1440,900 \
      --dump-dom "http://127.0.0.1:$port/$query" 2>/dev/null)
    if printf '%s' "$dom" | grep -q '"pass":true'; then :; else
      fails=$((fails+1))
      note="$note $mode: $(printf '%s' "$dom" | grep -o '"name":"[^"]*","ok":false[^}]*' | head -3 | tr '\n' ' ')"
    fi
  done

  kill "$pid" 2>/dev/null
  rm -rf "$tmp"
  local dur=$((SECONDS-start))
  if [ $fails -eq 0 ]; then
    record "co-op smoke (sse+poll)" PASS "$dur" "both transports played a card"
  else
    record "co-op smoke (sse+poll)" FAIL "$dur" "$note"
  fi
}

# ---- co-op piles: two playtest notes were visual (the second tavern back printed over
# the label; the empty discard slot overflowed its art box). Measured as boxes at four
# widths, because a screenshot comparison would flake on fonts and catch neither.
piles_stage() {
  only_skip "co-op piles (5 widths)" && return
  local start=$SECONDS
  if ! command -v chromium >/dev/null; then
    record "co-op piles (5 widths)" SKIP 0 "chromium not installed"; return
  fi
  local out rc
  out=$(timeout 240 node scripts/coop-shots.mjs 2>&1); rc=$?
  local dur=$((SECONDS-start))
  if [ $rc -eq 0 ]; then record "co-op piles (5 widths)" PASS "$dur" "one tavern back, placeholder inside its box, stats in one line, hand centred, rail fits"
  else record "co-op piles (5 widths)" FAIL "$dur" "$(printf '%s' "$out" | grep FAIL | head -3 | tr '\n' ' ')"; fi
}

# ---- layout stage: the co-op table shares the solo DOM, so a room-only CSS rule can
# silently flatten the solo board (it happened). Metrics against a committed baseline,
# not pixels: no font or antialiasing flake, and the failure names the element.
layout_stage() {
  only_skip "solo layout" && return
  local start=$SECONDS
  if ! command -v chromium >/dev/null; then
    record "solo layout" SKIP 0 "chromium not installed"; return
  fi
  local out
  out=$(timeout 180 node scripts/layout-check.mjs 2>&1); local rc=$?
  local dur=$((SECONDS-start))
  if [ $rc -eq 0 ]; then record "solo layout" PASS "$dur" "board geometry matches docs/layout-baseline.json"
  else record "solo layout" FAIL "$dur" "$(printf '%s' "$out" | tail -4 | tr '\n' ' ')"; fi
}

warm_cache_stage() {
  only_skip "warm cache" && return
  local start=$SECONDS
  if ! command -v chromium >/dev/null; then
    record "warm cache" SKIP 0 "chromium not installed"; return
  fi
  local port tmp pid out rc dur
  port=$(python3 - <<'PY2'
import socket
s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()
PY2
)
  tmp=$(mktemp -d)
  ./bin/regicide -addr "127.0.0.1:$port" -data "$tmp" >"$tmp/server.log" 2>&1 &
  pid=$!
  for _ in $(seq 1 50); do
    if curl -fsS "http://127.0.0.1:$port/api/health" >/dev/null 2>&1; then break; fi
    sleep 0.2
  done
  out=$(timeout 200 node scripts/warm-cache-check.mjs "http://127.0.0.1:$port" 2>&1); rc=$?
  kill "$pid" 2>/dev/null; rm -rf "$tmp"
  dur=$((SECONDS-start))
  if [ $rc -eq 0 ]; then record "warm cache" PASS "$dur" "two loads, one profile, menus work both times"
  else record "warm cache" FAIL "$dur" "$(printf '%s' "$out" | tail -4 | tr '\n' ' ')"; fi
}

lane_table() {
  coop_stage
  piles_stage
  layout_stage
}

# ---------------------------------------------------------------------------
# gecko lane: the engine the players actually use. Chromium is the default
# everywhere else; a Blink-only bug has shipped twice because of that.
# ---------------------------------------------------------------------------
gecko_stage() {
  only_skip "gecko smoke" && return
  local start=$SECONDS
  # Firefox alone is enough: the driver speaks Marionette, which Firefox has built in.
  # This used to need geckodriver, a separate binary Debian does not package, so both Gecko
  # stages skipped on every host without it — including this one.
  if ! command -v firefox-esr >/dev/null && ! command -v firefox >/dev/null; then
    record "gecko smoke" SKIP 0 "firefox not installed"; return
  fi
  local port tmp pid ok=0 out rc note=""
  port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')
  tmp=$(mktemp -d)
  ./bin/regicide -addr "127.0.0.1:$port" -data "$tmp" >"$tmp/server.log" 2>&1 &
  pid=$!
  for _ in $(seq 1 50); do
    if curl -fsS "http://127.0.0.1:$port/api/health" >/dev/null 2>&1; then ok=1; break; fi
    sleep 0.1
  done
  if [ $ok -eq 0 ]; then
    record "gecko smoke" FAIL $((SECONDS-start)) "server did not answer"
    kill "$pid" 2>/dev/null; rm -rf "$tmp"; return
  fi
  out=$(timeout 240 node scripts/gecko-smoke.mjs --base "http://127.0.0.1:$port" 2>&1); rc=$?
  note=$(printf '%s' "$out" | grep -E "FAIL" | head -2 | tr '\n' ' ')
  kill "$pid" 2>/dev/null
  rm -rf "$tmp"
  local dur=$((SECONDS-start))
  if [ $rc -eq 0 ]; then record "gecko smoke" PASS "$dur" "solo, co-op sse, co-op poll in Firefox"
  else record "gecko smoke" FAIL "$dur" "$note"; fi
}

# The co-op phone board in Gecko, as a contract: one column, no auto-placed grid items,
# pile art containing its cards, and a hand that keeps its width with the peek open.
gecko_layout_stage() {
  only_skip "gecko phone layout" && return
  local start=$SECONDS
  if ! command -v firefox-esr >/dev/null && ! command -v firefox >/dev/null; then
    record "gecko phone layout" SKIP 0 "firefox not installed"; return
  fi
  local port tmp pid ok=0 out rc
  port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')
  tmp=$(mktemp -d)
  ./bin/regicide -addr "127.0.0.1:$port" -data "$tmp" >"$tmp/server.log" 2>&1 &
  pid=$!
  for _ in $(seq 1 50); do
    if curl -fsS "http://127.0.0.1:$port/api/health" >/dev/null 2>&1; then ok=1; break; fi
    sleep 0.1
  done
  if [ $ok -eq 0 ]; then
    record "gecko phone layout" FAIL $((SECONDS-start)) "server did not answer"
    kill "$pid" 2>/dev/null; rm -rf "$tmp"; return
  fi
  out=$(timeout 240 node scripts/layout-gecko.mjs --base "http://127.0.0.1:$port" 2>&1); rc=$?
  kill "$pid" 2>/dev/null
  rm -rf "$tmp"
  local dur=$((SECONDS-start))
  if [ $rc -eq 0 ]; then record "gecko phone layout" PASS "$dur" "one column, no auto-placed items, at 360 and 390"
  else record "gecko phone layout" FAIL "$dur" "$(printf '%s' "$out" | grep FAIL | head -2 | tr '\n' ' ')"; fi
}

lane_gecko() {
  gecko_stage
  gecko_layout_stage
}

# ---------------------------------------------------------------------------
# net lane: paused TCP link and disconnect/reclaim.
# ---------------------------------------------------------------------------
# ---- stream drop (campaign B13): a paused TCP link proves the 12 s silence watchdog
# raises the connection chip, and that a resumed link applies the in-flight action once.
# CDP network emulation did not freeze the SSE stream, so this uses a proxy that stops
# forwarding bytes while keeping both sockets open.
drop_stage() {
  only_skip "stream drop (B13)" && return
  local start=$SECONDS
  if ! command -v chromium >/dev/null; then
    record "stream drop (B13)" SKIP 0 "chromium not installed"; return
  fi
  local out rc
  out=$(timeout 120 node scripts/stream-drop.mjs 2>&1); rc=$?
  local dur=$((SECONDS-start))
  if [ $rc -eq 0 ]; then record "stream drop (B13)" PASS "$dur" "chip at 12s, recovers, one action"
  else record "stream drop (B13)" FAIL "$dur" "$(printf '%s' "$out" | grep '"ok":false' | head -2 | tr '\n' ' ')"; fi
}

# ---- disconnect/reclaim/end sheet (campaign B7, B8, B16): the shared table never
# observed these. Two real profiles, a short bot-fill window (`-botfill 3s`, the real
# code path without a real minute), then a forced loss for the end sheet: guest has no
# Play again, the host's download is a JSONL and Watch the replay mints a ticket.
disconnect_stage() {
  only_skip "disconnect + end sheet" && return
  local start=$SECONDS
  if ! command -v chromium >/dev/null; then
    record "disconnect + end sheet" SKIP 0 "chromium not installed"; return
  fi
  local out rc
  out=$(timeout 180 node scripts/coop-disconnect.mjs 2>&1); rc=$?
  local dur=$((SECONDS-start))
  if [ $rc -eq 0 ]; then record "disconnect + end sheet" PASS "$dur" "bot at 3s, reclaim, sheet roles"
  else record "disconnect + end sheet" FAIL "$dur" "$(printf '%s' "$out" | grep '"ok":false' | head -2 | tr '\n' ' ')"; fi
}

# ---- reveal pacing (0.9.8): while a reveal is on screen the room sequence may not
# move. A real room, two bot seats and a host seat played over the API; the sampler
# compares the panel element with the sequence, so a queue handover is not a violation.
reveal_stage() {
  only_skip "reveal pacing" && return
  local start=$SECONDS
  if ! command -v chromium >/dev/null; then
    record "reveal pacing" SKIP 0 "chromium not installed"; return
  fi
  local out rc
  out=$(timeout 120 node scripts/reveal-pace.mjs 2>&1); rc=$?
  local dur=$((SECONDS-start))
  if [ $rc -eq 0 ]; then record "reveal pacing" PASS "$dur" "$(printf '%s' "$out" | grep -o '"detail":"[^"]*"' | tail -2 | tr '\n' ' ')"
  else record "reveal pacing" FAIL "$dur" "$(printf '%s' "$out" | grep '"ok":false' | head -2 | tr '\n' ' ')"; fi
}

lane_net() {
  drop_stage
  disconnect_stage
  reveal_stage
}

# ---------------------------------------------------------------------------
# run
# ---------------------------------------------------------------------------
LANE_ORDER=(fast ui table gecko net)
declare -A LANE_FN=(
  [fast]=lane_fast
  [ui]=lane_ui
  [table]=lane_table
  [gecko]=lane_gecko
  [net]=lane_net
)
# The browser stages of each lane, for the SKIP rows a limited run prints.
# Every stage a skipped lane contributes: 4 + 3 + 2 + 3 = 12, which is what keeps the
# 32-row contract true under GATE_FAST=1. "warm cache" was added to the ui lane after
# this list was written, so the fast lane reported 31 rows and failed the count with
# "a lane died before reporting" — the count caught a missing name, not a dead lane.
SKIP_UI=("ui smoke (2 viewports)" "exact kill (C4/C6)" "seat lifecycle smoke" "warm cache")
SKIP_TABLE=("co-op smoke (sse+poll)" "co-op piles (5 widths)" "solo layout")
SKIP_GECKO=("gecko smoke" "gecko phone layout")
SKIP_NET=("stream drop (B13)" "disconnect + end sheet" "reveal pacing")

lane_enabled() { # name
  [ "${GATE_FAST:-0}" = "1" ] || return 0
  [ "$1" = "fast" ]
}

skip_lane() { # name why
  local -a names=()
  case "$1" in
    ui) names=("${SKIP_UI[@]}") ;;
    table) names=("${SKIP_TABLE[@]}") ;;
    gecko) names=("${SKIP_GECKO[@]}") ;;
    net) names=("${SKIP_NET[@]}") ;;
  esac
  local n
  for n in "${names[@]}"; do skip_stage "$n" "$2"; done
}

# Preflight: the browser lanes need bin/regicide, so these three run before any lane
# and stop the run if they fail. They are three of the 32 rows. They ignore --only:
# skipping the build makes every later stage fail for the wrong reason.
pf_failed=0
ONLY_SAVED=("${ONLY_ENTRIES[@]}"); ONLY_ENTRIES=()
pf_pass=0
stage "gofmt"    60  bash -c 'test -z "$(gofmt -l src)"' || pf_failed=1
stage "go vet"   120 bash -c 'go vet ./src/...' || pf_failed=1
stage "go build" 120 bash -c 'go build -o bin/regicide regicide/cmd/regicide' || pf_failed=1
ONLY_ENTRIES=("${ONLY_SAVED[@]}")
# Three rows came from the preflight and passed; they are not evidence that --only matched.
[ "$pf_failed" -eq 0 ] && pf_pass=3
if [ $pf_failed -ne 0 ]; then
  printf '\n=== gate ===\n'
  printf '%s\n' "${ROWS[@]}"
  printf '\npreflight failed: no lane started\n'
  exit 1
fi

# Each enabled lane runs in its own subshell and writes its own rows. A lane that is
# off prints SKIP rows for its stages, so the table always lists all 27.
declare -A LANE_PID=()
for lane in "${LANE_ORDER[@]}"; do
  if lane_enabled "$lane"; then
    ( GATE_LANE_FILE="$LANE_DIR/$lane.txt"; "${LANE_FN[$lane]}" ) &
    LANE_PID[$lane]=$!
  else
    skip_lane "$lane" "GATE_FAST=1"
  fi
done

for lane in "${LANE_ORDER[@]}"; do
  if [ -n "${LANE_PID[$lane]:-}" ]; then wait "${LANE_PID[$lane]}"; fi
done

# Assemble the table in lane order, then count.
for lane in "${LANE_ORDER[@]}"; do
  if [ -f "$LANE_DIR/$lane.txt" ]; then
    while IFS=$'\t' read -r status row; do
      ROWS+=("$row")
      case "$status" in
        PASS) PASS=$((PASS+1)) ;;
        SKIP) SKIP=$((SKIP+1)) ;;
        *)    FAIL=$((FAIL+1)) ;;
      esac
    done <"$LANE_DIR/$lane.txt"
  fi
done

printf '\n=== gate ===\n'
for row in "${ROWS[@]}"; do printf '%s\n' "$row"; done
printf '\n%d passed, %d failed, %d skipped — %ds wall\n' "$PASS" "$FAIL" "$SKIP" "$((SECONDS-START))"

# Write the record: what ran, on which tree, with every row's own note - the note is where a
# failure's detail lives, so this file is enough to attribute a red lane after the fact.
if [ -n "$GATE_LOG" ]; then
  {
    printf 'gate run %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    printf 'args: %s\n' "$*"
    printf 'tree: %s @ %s\n' "$PWD" "$(git rev-parse --short HEAD 2>/dev/null || printf 'not a repo')"
    printf '\n=== gate ===\n'
    for row in "${ROWS[@]}"; do printf '%s\n' "$row"; done
    printf '\n%d passed, %d failed, %d skipped — %ds wall\n' "$PASS" "$FAIL" "$SKIP" "$((SECONDS-START))"
  } >"$GATE_LOG" 2>/dev/null || GATE_LOG=""
  if [ -n "$GATE_LOG" ] && [ "$FAIL" -ne 0 ]; then
    printf 'gate log: %s\n' "$GATE_LOG"
  fi
fi

# A lane that dies before writing its rows must not shrink the gate silently: the
# table is the evidence, and 32 is the contract (docs/PROCESS.md). The warm-cache stage added one.
EXPECTED_STAGES=33
if [ $((PASS + FAIL + SKIP)) -ne $EXPECTED_STAGES ]; then
  printf 'gate listed %d stages, expected %d: a lane died before reporting\n' \
    "$((PASS + FAIL + SKIP))" "$EXPECTED_STAGES"
  exit 1
fi
# A --only run in which nothing ran would pass by printing 32 SKIP rows, which is the
# same shape as success. It exits 2 instead: the entries are the error. The preflight
# always runs, so its three passes cannot count as a match — unless an entry names one of
# them, which `--only gofmt` legitimately does. The check is run-wide, not per entry: a
# run asked for one real stage and one typo has done the work it was asked for, and every
# SKIP row's note still prints the full list that was asked for.
only_preflight=0
if [ "${#ONLY_ENTRIES[@]}" -gt 0 ]; then
  for pf in gofmt "go vet" "go build"; do
    only_matches "$pf" && only_preflight=1
  done
fi
if [ "${#ONLY_ENTRIES[@]}" -gt 0 ] && [ "$only_preflight" -eq 0 ] && [ $((PASS + FAIL - pf_pass)) -eq 0 ]; then
  printf 'no stage matched --only %q\n' "$(only_label)" >&2
  exit 2
fi
[ "$FAIL" -eq 0 ] || exit 1
