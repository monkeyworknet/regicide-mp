#!/usr/bin/env python3
"""Assert the shipped bot still plays at strength, at every table size.

    python3 tools/bench/shippedfloor.py 3:/tmp/s3.txt 4:/tmp/s4.txt 1:/tmp/s1.txt

1.0.0 ships one bot and no ladder, so this is the only policy the gate measures. Each
argument is `<seats>:<coopbench output>`.

The floors are deliberately far below the measured results (41.5 % / 18.6 % / 8.6 % over
2000 games). At n=200 the interval is about +/-6.8 points at three seats and +/-5.3 at one,
and this is a tripwire for a real regression, not a tuning instrument. A substituted action
always fails — that is the one thing a policy must never do — because the solo legality bug
shipped for months behind a bench that counted substitutions as wins.
"""
import re
import sys

# seats -> (min win %, min royals cleared)
FLOORS = {
    3: (30.0, 8.6),
    4: (12.0, 7.4),
    1: (5.5, 8.4),
}


def read(path):
    text = open(path).read()
    win = re.search(r"^\s*wins\s+([\d.]+)\s*%", text, re.M)
    roy = re.search(r"^\s*royals cleared\s+([\d.]+)", text, re.M)
    subs = re.search(r"^\s*substitutions\s+(\d+)", text, re.M)
    if not (win and roy and subs):
        return None
    return float(win.group(1)), float(roy.group(1)), int(subs.group(1))


def main(argv):
    if len(argv) < 2:
        print("usage: shippedfloor.py <seats>:<bench output> ...", file=sys.stderr)
        return 2
    failed = False
    for arg in argv[1:]:
        if ":" not in arg:
            print(f"bad argument {arg!r}, want <seats>:<path>", file=sys.stderr)
            return 2
        seats_s, path = arg.split(":", 1)
        seats = int(seats_s)
        if seats not in FLOORS:
            print(f"no floor for {seats} seats", file=sys.stderr)
            return 2
        min_win, min_roy = FLOORS[seats]
        got = read(path)
        if got is None:
            print(f"{seats} seats: could not read {path}", file=sys.stderr)
            return 1
        win, roy, subs = got
        print(f"{seats} seats: wins {win:.1f}% (floor {min_win}), royals {roy:.2f} "
              f"(floor {min_roy}), substitutions {subs}")
        if subs != 0:
            print(f"FAIL: {seats} seats had {subs} actions the rules refused", file=sys.stderr)
            failed = True
        if win < min_win:
            print(f"FAIL: {seats} seats win rate {win:.1f}% is below {min_win}%", file=sys.stderr)
            failed = True
        if roy < min_roy:
            print(f"FAIL: {seats} seats royals {roy:.2f} is below {min_roy}", file=sys.stderr)
            failed = True
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
