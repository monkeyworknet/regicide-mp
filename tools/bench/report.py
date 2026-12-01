#!/usr/bin/env python3
"""Regenerate the bot results artifacts from recorded bench runs.

    python3 tools/bench/report.py

Reads every run file in artifacts/bench/runs/*.json (written by scripts/bench.sh),
maintains docs/bench/history.json, and rewrites two checked-in files:

  docs/bench/baseline.json   the reference run every later run is compared against
  docs/BOT-RESULTS.md        the human and dashboard view of every recorded run

The dashboard at :9411 reads docs/BOT-RESULTS.md on every request, so there is no
separate publish step: run scripts/bench.sh and the page is current.

Statistics policy (docs/BENCH.md): a run with any substituted action is refused as a
baseline, and a wing rate difference is only called real when it replicates on a second
suite. This script therefore reports raw numbers and deltas, and never claims a winner.
"""
import glob
import json
import os
import subprocess
import sys
from datetime import datetime, timezone

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
RUNS = os.path.join(ROOT, "artifacts", "bench", "runs")
HISTORY = os.path.join(ROOT, "docs", "bench", "history.json")
BASELINE = os.path.join(ROOT, "docs", "bench", "baseline.json")
RESULTS = os.path.join(ROOT, "docs", "BOT-RESULTS.md")

BASELINE_LABEL = "P0"

# 1.0.0 ships one bot and no ladder (docs/PLAN-1.0.0.md). The retired policy is kept as the
# yardstick: it is what 0.9.x played, and "twice the old bot" is a claim a reader can check.
SHIPPED = "human-coop"
RETIRED = "human-engine"


def git(*args):
    try:
        return subprocess.check_output(["git", *args], cwd=ROOT, text=True).strip()
    except Exception:
        return ""


def load_runs():
    runs = {}
    for path in sorted(glob.glob(os.path.join(RUNS, "*.json"))):
        try:
            with open(path) as f:
                run = json.load(f)
        except (json.JSONDecodeError, OSError) as e:
            print(f"skip {path}: {e}", file=sys.stderr)
            continue
        run.setdefault("label", os.path.basename(path)[:-5])
        run.setdefault("captured_at", datetime.fromtimestamp(
            os.path.getmtime(path), timezone.utc).isoformat(timespec="seconds"))
        runs[run["label"]] = run
    return runs


def wilson(wins, n, z=1.96):
    if n == 0:
        return (0.0, 0.0)
    p = wins / n
    d = 1 + z * z / n
    c = p + z * z / (2 * n)
    r = z * ((p * (1 - p) / n + z * z / (4 * n * n)) ** 0.5)
    return (max(0.0, (c - r) / d), min(1.0, (c + r) / d))


def pct(x):
    return f"{x * 100:.1f} %"


def suite_key(s):
    return s.get("suite", "?")


def find(run, suite):
    for s in run.get("suites", []):
        if suite_key(s) == suite:
            return s
    return None


def load_history():
    if not os.path.exists(HISTORY):
        return {"schema_version": 1, "runs": []}
    with open(HISTORY) as f:
        return json.load(f)


def save_history(hist, runs):
    known = {r["label"] for r in hist["runs"]}
    for label in sorted(runs):
        run = runs[label]
        if label in known:
            # Refresh in place so a re-run of a label replaces its row.
            hist["runs"] = [r for r in hist["runs"] if r["label"] != label]
        hist["runs"].append({
            "label": label,
            "mode": run.get("mode"),
            "n": run.get("n"),
            "captured_at": run.get("captured_at"),
            # The commit travels with the run, not with whatever HEAD happens to be when
            # the report is regenerated. Dropping it here put e4aaa9b in baseline.json —
            # a commit that did not produce those numbers.
            "commit": run.get("commit"),
            "suites": [
                {
                    "suite": suite_key(s), "seats": s.get("seats"),
                    "seedPrefix": s.get("seedPrefix"),
                    "oracle": bool(run.get("oracle")),
                    "policy": s.get("policy"), "mix": s.get("mix"),
                    "games": s.get("games"), "wins": s.get("wins"),
                    "winRate": s.get("winRate"), "royals": s.get("royals"),
                    "turns": s.get("turns"), "maxTurns": s.get("maxTurns"),
                    "lostFor": s.get("lostFor"), "subs": s.get("subs"),
                }
                for s in run.get("suites", [])
            ],
        })
    hist["runs"].sort(key=lambda r: (r.get("captured_at") or "", r["label"]))
    with open(HISTORY, "w") as f:
        json.dump(hist, f, indent=2, sort_keys=True)
        f.write("\n")


def write_baseline(runs):
    """The reference run: the earliest labelled BASELINE_LABEL, else the earliest run."""
    ordered = sorted(runs.values(), key=lambda r: (r.get("captured_at") or "", r["label"]))
    chosen = next((r for r in ordered if r["label"] == BASELINE_LABEL), None)
    if chosen is None and ordered:
        chosen = ordered[0]
    if chosen is None:
        return None
    for s in chosen.get("suites", []):
        if (s.get("subs") or 0) > 0:
            print(f"refusing to promote {chosen['label']}: {s['subs']} substituted actions "
                  f"in suite {s.get('suite')}", file=sys.stderr)
            return None
    doc = {
        "schema_version": 1,
        "captured_at": chosen.get("captured_at"),
        "commit": chosen.get("commit") or git("rev-parse", "HEAD"),
        "engine_version": None,
        "rules": {"theme": "simple", "default_rules": True, "allow_overpay_discard": False},
        "bench": {"command": "coopbench -strict", "strict": True, "seed_format": "<prefix>-<i>"},
        "suites": [],
    }
    for s in chosen.get("suites", []):
        lo, hi = wilson(s.get("wins", 0), s.get("games", 0))
        doc["suites"].append({
            "name": suite_key(s),
            "seed_prefix": s.get("seedPrefix"),
            "n": s.get("n"),
            "seats": s.get("seats"),
            "policy": s.get("policy"),
            "mix": s.get("mix"),
            "metrics": {
                "games": s.get("games"), "wins": s.get("wins"),
                "win_rate": s.get("winRate"), "win_rate_ci95": [round(lo, 4), round(hi, 4)],
                "royals_mean": s.get("royals"), "turns_mean": s.get("turns"),
                "max_turns": s.get("maxTurns"), "lost_for": s.get("lostFor"),
                "substitutions": s.get("subs"),
            },
        })
    with open(BASELINE, "w") as f:
        json.dump(doc, f, indent=2, sort_keys=True)
        f.write("\n")
    return doc


# MIN_QUOTE_GAMES is the smallest run a headline number may be quoted from. A 400-game run
# has a +/-3.5 point interval at a 30 % win rate, wider than most of the deltas this table
# reports; quoting one beside a 2000-game figure is how the same table once showed the
# baseline at 29.5 % and the candidate at 30.8 % when the real figures were 26.5 % and 37.8 %.
MIN_QUOTE_GAMES = 1000


def best_metric(hist, policy, seats):
    """The most trustworthy measurement of one policy: largest sample, then most recent."""
    best_key, best_val = None, None
    for run in hist.get("runs", []):
        for s in run.get("suites", []):
            # history stores the flag per suite, the raw run file per run: a checked-in
            # history that only carried the run-level flag made this exclusion unreachable.
            if run.get("oracle") or s.get("oracle"):
                continue  # a clairvoyant run measures a probe, not a policy
            if s.get("policy") != policy or s.get("seats") != seats:
                continue
            games = s.get("games") or 0
            if games < MIN_QUOTE_GAMES:
                continue
            key = (games, run.get("captured_at") or "")
            if best_key is None or key > best_key:
                best_key, best_val = key, s.get("winRate")
    return best_val


def loss_mix(s):
    lost = s.get("lostFor") or {}
    total = sum(lost.values()) or 1
    act = lost.get("cannot_act", 0)
    dfd = lost.get("cannot_defend", 0)
    return f"{act} / {dfd}"


def write_results(runs, hist, baseline):
    base_by_suite = {}
    for s in (baseline or {}).get("suites", []):
        base_by_suite[s["name"]] = s["metrics"]

    out = []
    out.append("# Bot results\n")
    out.append("Generated by `python3 tools/bench/report.py` from `scripts/bench.sh` runs.\n")
    out.append("Do not edit by hand. Raw per-seed rows live in `artifacts/bench/runs/` "
               "(gitignored); `docs/bench/history.json` is the checked-in record.\n")
    out.append("\nEvery number here comes from a **strict** run: a substituted action "
               "fails the run, because a game in which the policy asked for something the "
               "rules refuse is not a game the policy played.\n")

    ref = (baseline or {}).get("captured_at", "—")
    out.append(f"\n## Baseline (recorded {ref})\n\n")
    out.append("| Suite | Seats | Policy | n | Wins | WinRate | Royals | Turns | "
               "LostFor (act / defend) | Subs |\n")
    out.append("|---|---|---|---|---|---|---|---|---|---|\n")
    for s in (baseline or {}).get("suites", []):
        m = s["metrics"]
        out.append(
            f"| {s['name']} | {s['seats']} | {s['policy']} | {m['games']} | {m['wins']} | "
            f"{pct(m['win_rate'] or 0)} | {m['royals_mean']:.2f} | {m['turns_mean']:.1f} | "
            f"{loss_mix({'lostFor': m['lost_for']})} | {m['substitutions']} |\n")

    out.append("\n## History\n\n")
    out.append("Delta is royals cleared against the baseline row for the same suite.\n\n")
    out.append("| Phase | Date | Suite | Policy | n | WinRate | Royals | Delta |\n")
    out.append("|---|---|---|---|---|---|---|---|\n")
    for run in hist.get("runs", []):
        date = (run.get("captured_at") or "")[:10]
        for s in run.get("suites", []):
            r = s.get("royals") or 0.0
            b = base_by_suite.get(s["suite"], {}).get("royals_mean")
            delta = "—" if b is None else f"{r - b:+.2f}"
            policy = s.get("policy") or "?"
            if s.get("mix"):
                policy = f"{policy} + {s['mix']}"
            out.append(
                f"| {run['label']} | {date} | {s['suite']} | {policy} | {s.get('games')} | "
                f"{pct(s.get('winRate') or 0)} | {r:.2f} | {delta} |\n")

    out.append("\n## The shipped bot\n\n")
    out.append("1.0.0 ships one bot and no ladder. A host cannot choose a strength, because "
               "the two rungs below the top one measured weaker than the policy they replaced: "
               "at three seats the old ladder gave 8.5 % (Jack) and 18.1 % (Queen) against the "
               "retired bot's 26.5 %. The rows below are the largest recorded samples "
               "(1000+ games minimum); the retired row is the yardstick, not a fallback.\n\n")
    out.append("| Policy | 3 players | 4 players | solo |\n|---|---|---|---|\n")
    for label, policy in (("shipped", SHIPPED), ("retired (0.9.x)", RETIRED)):
        cells = []
        for seats in (3, 4, 1):
            v = best_metric(hist, policy, seats)
            cells.append("—" if v is None else pct(v))
        out.append(f"| {label} | " + " | ".join(cells) + " |\n")
    out.append("\nA floor, not a target: the gate fails if the shipped bot drops below 30 % at "
               "three seats, 13 % at four, or 6 % solo, because those are far enough below the "
               "measured figures to catch a regression without failing on noise.\n")

    out.append("\n## Notes\n\n")
    out.append("- `lostFor` splits the two loss causes: `cannot_act` (no card and no "
               "Jester) and `cannot_defend` (the hand could not pay). `docs/BOT.md` used to "
               "state that every loss was `cannot_defend`; the measured mix is not.\n")
    out.append("- At n=2000 the 95 % interval on a win rate near 11 % is about ±1.4 points. "
               "At n=400 it is about ±3.5. A 400-game run can detect a large regression and "
               "cannot confirm a small improvement.\n")
    out.append("- Suite choice alone moves the three-seat win rate by roughly two points, so "
               "never compare across prefixes.\n")

    with open(RESULTS, "w") as f:
        f.writelines(out)
    return RESULTS


def main():
    runs = load_runs()
    if not runs:
        print("no runs in artifacts/bench/runs/ — run scripts/bench.sh first", file=sys.stderr)
        return 1
    hist = load_history()
    save_history(hist, runs)
    baseline = write_baseline(runs)
    path = write_results(runs, hist, baseline)
    print(f"wrote {os.path.relpath(path, ROOT)} and {os.path.relpath(BASELINE, ROOT)}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
