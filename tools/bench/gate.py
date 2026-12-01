#!/usr/bin/env python3
"""gate.py is the gate's bot tripwire: compare two fresh runs against the recorded baseline.

    python3 tools/bench/gate.py docs/bench/baseline.json four.json solo.json

It fails when a run substituted an illegal action (always a bug), or when a win rate has
fallen further than the sample size can explain. The tolerances are deliberately wide:
200 games carry about +/-4.4 points at a win rate near 10 %, so this stage is a tripwire
for a real regression, not an instrument for tuning. Phase comparisons belong in
scripts/bench.sh with 2000 seeds and a paired analysis (docs/BENCH.md).
"""
import json
import sys

# Tolerance in percentage points, by seat count. Looser where the historical rate is
# low, because a fixed point budget is a bigger share of a smaller number.
WIN_TOLERANCE = {1: 6.0, 2: 6.0, 3: 8.0, 4: 6.0}
ROYAL_TOLERANCE = 0.9


def load(path):
    with open(path) as f:
        return json.load(f)


def main(argv):
    if len(argv) < 2:
        print("usage: gate.py <baseline.json> <run.json> [run.json...]", file=sys.stderr)
        return 2
    baseline = load(argv[1])
    # The baseline is keyed by suite name; a fresh gate run is keyed by seat count,
    # because it uses its own seed prefix and only needs the shape.
    ref = {}
    for s in baseline.get("suites", []):
        ref.setdefault(s["seats"], []).append(s["metrics"])

    failed = False
    for path in argv[2:]:
        run = load(path)
        seats = run.get("seats")
        if run.get("subs", 0) != 0:
            print(f"FAIL {path}: {run['subs']} substituted actions — always a policy bug")
            failed = True
        rows = ref.get(seats) or []
        if not rows:
            print(f"skip {path}: no baseline row for {seats} seats")
            continue
        best_w = max(r["win_rate"] or 0 for r in rows)
        best_r = max(r["royals_mean"] or 0 for r in rows)
        # A loose floor: the gate run's own prefix differs from the baseline's, which
        # alone moves the rate a couple of points, so the tripwire tolerates that.
        floor_w = max(0.0, best_w * 100 - WIN_TOLERANCE.get(seats, 6.0))
        floor_r = best_r - ROYAL_TOLERANCE
        w = (run.get("winRate") or 0) * 100
        r = run.get("royals") or 0
        verdict = "ok"
        if w < floor_w:
            verdict = f"FAIL win rate {w:.1f}% < floor {floor_w:.1f}%"
            failed = True
        if r < floor_r:
            verdict = f"FAIL royals {r:.2f} < floor {floor_r:.2f}"
            failed = True
        print(f"{seats} seats: wins {w:.1f}% (floor {floor_w:.1f}%), "
              f"royals {r:.2f} (floor {floor_r:.2f}%), subs {run.get('subs')} — {verdict}")

    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
