#!/usr/bin/env bash
# Cross-checks three sets of R-IDs:
#   dossier matrix (docs/research/01-rules-dossier.md Appendix B)
#   ledger        (docs/rules-coverage.md)
#   go tests      (func TestR0xx_*)
# IDs are normalised by removing non-digits so R-013 == R013 == TestR013_.
# It also resolves every literal `TestName` the ledger cites, so the ledger cannot
# point at a test that was renamed or never written.
set -euo pipefail
cd "$(dirname "$0")/../.."

norm() { grep -oE 'R-?[0-9]{3}' "$@" 2>/dev/null | sed 's/R-\?/R/' | sort -u || true; }
assert_scan() { [ -n "$2" ] || { echo "FAIL: the $1 scan produced nothing"; exit 1; }; }
dossier=$(norm docs/research/01-rules-dossier.md)
ledger=$(norm docs/rules-coverage.md)
assert_scan dossier "$dossier"
assert_scan ledger "$ledger"
# ONE grep over the tree, not one process per file. The per-file form (xargs, then find -exec)
# spawned hundreds of greps, and under the gate's parallel load a fork occasionally failed; the
# `|| true` that guarded the pipeline then masked it, the list came back short, and the script
# reported a test that exists as missing. That failed 2-in-10 under induced load and 0-in-30
# idle, which read as a real ledger gap. A single grep cannot lose a batch, and an empty result
# is now a loud failure rather than a quiet one.
scan() { grep -rhoE "$1" --include='*_test.go' src 2>/dev/null || true; }
tests=$(scan 'func TestR[0-9]{3}_' | grep -oE 'R[0-9]{3}' | sort -u)
if [ -z "$tests" ]; then echo "FAIL: the test scan found nothing (broken scan or a failed spawn)"; exit 1; fi

total=$(grep -c . <<< "$dossier" || true)
[ "$total" -eq 0 ] && { echo "no R-IDs found in dossier"; exit 1; }

miss_ledger=0; miss_tests=0
while read -r id; do
  [ -z "$id" ] && continue
  # Here-strings, not pipes. `grep -q` exits at the first match, which SIGPIPEs the printf
  # feeding it; under `set -o pipefail` the pipeline then fails, so an ID that IS present gets
  # counted as missing. Timing-dependent, hence 3-in-30 under load and 0-in-30 idle — and it
  # reported real-sounding gaps in the ledger for rows that were correct.
  grep -qx "$id" <<< "$ledger" || { echo "ledger missing $id"; miss_ledger=$((miss_ledger+1)); }
  grep -qx "$id" <<< "$tests" || miss_tests=$((miss_tests+1))
done <<< "$dossier"

covered=$(( total - miss_tests ))
echo "rules: $covered/$total matrix rows have tests; ledger gaps: $miss_ledger"
if [ "$miss_ledger" -gt 0 ]; then exit 1; fi
# A zero-test state is only acceptable while there is no engine package at all;
# otherwise the scan itself is broken and must fail loudly.
if [ "$(grep -c . <<< "$tests" || true)" -eq 0 ]; then
  if [ -d src/regicide/engine ]; then
    echo "FAIL: engine exists but no TestR0xx_* tests were found (broken scan?)"; exit 1
  fi
  echo "WARN: no engine package yet"; exit 0
fi
if [ "$miss_tests" -gt 0 ]; then echo "$miss_tests matrix rows without tests"; exit 1; fi

# Named tests in the ledger: literal backticked Test* names (an ellipsis means the row
# cites a family, not one function, and is skipped).
all_tests=$(scan '^func (Test[A-Za-z0-9_]+)' | awk '{print $2}' | sort -u)
if [ -z "$all_tests" ]; then echo "FAIL: no test functions found (broken scan or a failed spawn)"; exit 1; fi
named=$(grep -oE '`Test[A-Za-z0-9_]+`' docs/rules-coverage.md 2>/dev/null | tr -d '`' | sort -u || true)
missing=0
while read -r name; do
  [ -z "$name" ] && continue
  grep -qE "^${name}(_|$)" <<< "$all_tests" || { echo "ledger cites a missing test: $name"; missing=$((missing+1)); }
done <<< "$(grep -vx 'TestName' <<< "$named")"
if [ "$missing" -gt 0 ]; then echo "$missing cited test(s) do not exist"; exit 1; fi
