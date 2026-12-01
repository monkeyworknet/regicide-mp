#!/usr/bin/env bash
# bench.sh runs the bot measurement matrix and regenerates the results artifacts.
#
#   ./scripts/bench.sh P0            full matrix, n=2000 per suite (~15 s)
#   ./scripts/bench.sh P4 fast       fast matrix, n=400 (usable while iterating)
#   ./scripts/bench.sh P6 full       full matrix plus the holdout suites
#
# Every run is strict: a single substituted action fails the run, because a game in
# which the policy asked for something the rules refuse is not a game the policy played.
# Raw per-seed rows land in artifacts/bench/runs/<label>.json (gitignored);
# docs/bench/baseline.json and docs/BOT-RESULTS.md are regenerated from every run
# recorded there, so the history survives repeated invocations.
#
# Runtime, measured on the 6 vCPU host: n=2000 is ~4.4 s solo, ~2.6 s at three seats,
# ~2.0 s at four, ~1 s per random floor. The whole full matrix is under 20 s. When a
# search policy lands the same matrix costs ~70 ms per game instead of ~1 ms, so the
# labels matter: `fast` is for iteration, `full` is for a phase exit, `holdout` is run
# once and never during tuning.
set -euo pipefail
cd "$(dirname "$0")/.."

LABEL="${1:-adhoc}"
MODE="${2:-full}"

SEARCH=0
case "$MODE" in
  fast)   N=400;   SUITES="core" ;;
  search) N=400;   SUITES="core"; SEARCH=1 ;;
  full)   N=2000;  SUITES="core" ;;
  holdout) N=2000; SUITES="core holdout" ;;
  *) echo "usage: $0 <label> [fast|full|holdout|search]" >&2; exit 2 ;;
esac

GO111MODULE=off GOPATH="$PWD" go build -o bin/coopbench regicide/cmd/coopbench

RUN_DIR="artifacts/bench/runs"
mkdir -p "$RUN_DIR"
OUT="$RUN_DIR/$LABEL.json"

# One JSON row per suite, collected into a single run file.
: >"$OUT.tmp"
first=1
printf '{' >>"$OUT.tmp"
# The commit travels with the run: report.py used to stamp the baseline with whatever HEAD
# happened to be when the report was regenerated, which is not the code that produced it.
COMMIT=$(git rev-parse HEAD)
# A run from a dirty tree is not the commit it names. Say so, so a later reader does not
# attribute the numbers to a tree that never produced them.
if [ -n "$(git status --porcelain)" ]; then COMMIT="${COMMIT}+dirty"; fi
printf '"label":"%s","mode":"%s","n":%d,"commit":"%s","suites":[' \
  "$LABEL" "$MODE" "$N" "$COMMIT" >>"$OUT.tmp"

run_suite() { # name seats policy seed [mix]
  local name="$1" seats="$2" policy="$3" seed="$4" mix="${5:-}"
  local extra=""
  [ -n "$mix" ] && extra="-mix $mix"
  local f
  f=$(mktemp)
  # shellcheck disable=SC2086
  if ! ./bin/coopbench -n "$N" -seats "$seats" -policy "$policy" -seed "$seed" -strict -json "$f" $extra \
    >/dev/null; then
    echo "coopbench failed for $name (seats $seats, policy $policy, seed $seed)" >&2
    return 1
  fi
  python3 - "$name" "$f" <<'PY'
import json, sys
name, path = sys.argv[1], sys.argv[2]
d = json.load(open(path))
d["suite"] = name
print(json.dumps(d))
PY
  rm -f "$f"
}

emit() { # name seats policy seed [mix]
  local json
  # The status is checked explicitly: "json=$(run_suite ...)" runs in a subshell and errexit
  # is not inherited there, so a failed strict run would otherwise be appended as if it had
  # passed. Same class of bug as the bench substituting an illegal action.
  if ! json=$(run_suite "$@"); then
    echo "bench: suite '$1' failed (see coopbench output above) — aborting the run" >&2
    rm -f "$OUT.tmp"
    exit 1
  fi
  if [ $first -eq 0 ]; then printf ',' >>"$OUT.tmp"; fi
  first=0
  printf '%s' "$json" >>"$OUT.tmp"
}

# The core matrix. 1.0.0 ships one bot (human-coop) and keeps the retired one (human-engine)
# on the same prefixes so the comparison is like-for-like. random is the floor that proves
# the numbers are not an artefact of the rules alone.
for pol in human-coop human-engine; do
  emit "${pol}-solo"  1 "$pol" SOLO
  emit "${pol}-duo"   2 "$pol" DUO
  emit "${pol}-trio"  3 "$pol" CAPCHECK
  emit "${pol}-table" 4 "$pol" FOUR
done
emit floor1 1 random RANDFLOOR
emit floor4 4 random RANDFLOOR

# The search, and its one-world ablation. It is slower (tens of milliseconds per decision),
# so it runs at the fast sample size whatever the mode.
# The same seed prefixes as the suites above, deliberately: a policy compared against a
# different deal is not a comparison, and this script's own rules forbid it
# (docs/BENCH.md). A reviewer caught the first version using LOOK3/LOOK1 against
# CAPCHECK/SOLO, which made the recorded delta meaningless even though the direction
# happened to survive a same-prefix re-run.
if [ "$SEARCH" = "1" ]; then
  for pol in lookahead1 lookahead; do
    emit "${pol}3" 3 "$pol" CAPCHECK
    emit "${pol}1" 1 "$pol" SOLO
  done
fi

if [[ " $SUITES " == *" holdout "* ]]; then
  emit hold4 4 human-coop FOURHOLD
  emit hold1 1 human-coop SOLOHOLD
fi

printf ']}' >>"$OUT.tmp"
mv "$OUT.tmp" "$OUT"

python3 tools/bench/report.py
