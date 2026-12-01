#!/usr/bin/env python3
"""Scan the already-catalogued copy areas for bare English sentences.

Only files whose copy is fully extracted are checked (see COMPLETE_FILES). The rest
of the web copy is still un-extracted, so scanning it would flood the gate with
legacy strings. The point of this check is to stop *new* prose slipping back into a
converted module now that its copy lives in the catalogue.

`app.js` is deliberately absent: its board render region is still being extracted.
When that finishes, add it here and the check starts guarding the whole interface.

Rewritten 2026-12-01. The previous version hardcoded three regions in `main()` with
a dead first loop, so widening the file list silently scanned nothing and exited 0 -
a guard that reports success while checking nothing is the failure this check exists
to prevent. The `--self-test` flag now proves the scanner still catches a planted
sentence, and it is worth running after any change to this file.
"""
from __future__ import annotations

import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
WEB = ROOT / "src/regicide/server/web"

# A file belongs here when its copy is fully catalogued. Order matters only for output.
COMPLETE_FILES = [
    "endsheet.js",
    "format.js",
    "coop.js",
    "voice.js",
    "replay-viewer.js",
    "rematch.js",
    "tutorial.js",
]

STR_RE = re.compile(r"""(['"])([^'"\\\n]*?)\1""")
T_CALL_RE = re.compile(r"\bt\(\s*'([^']+)'")
I18N_DIR = WEB / "i18n"
COMMENT_RE = re.compile(r"^\s*(//|/\*|\*)")


def is_violation(s: str, prefix: str) -> bool:
    """True when `s` reads as prose a player would see, rather than code or a key."""
    s = s.strip()
    if not s or " " not in s:
        return False
    if len(s.split()) < 3:
        return False
    if not any(c.isalpha() for c in s):
        return False
    if s == s.upper():  # all-caps constants
        return False
    if s.startswith("#") or s.startswith("."):  # selectors
        return False
    if re.fullmatch(r"[A-Za-z_][\w.]*", s):  # key or identifier
        return False
    if re.fullmatch(r"(\{\w+\}\s*)+", s):  # placeholder-only
        return False
    # A CSS class list: every token lowercase and hyphen-free or hyphenated.
    toks = s.split()
    if len(toks) >= 2 and all(re.fullmatch(r"[a-z][a-z0-9-]*", w) for w in toks) \
            and any("-" in w for w in toks):
        return False
    # Already reading from the catalogue on this line.
    if re.search(r"\bt\(\s*['\"]" + re.escape(s) + r"['\"]", prefix):
        return False
    return True


MAP_KEY_RE = re.compile(r"""^\s*['"][^'"]+['"]\s*:""")


def scan_file(name: str) -> list[str]:
    path = WEB / name
    if not path.exists():
        return [f"{name}: missing (listed in COMPLETE_FILES but not on disk)"]
    found: list[str] = []
    for lineno, line in enumerate(path.read_text().splitlines(), start=1):
        if COMMENT_RE.match(line):
            continue
        # A quoted string in map-key position is a server code (`slow_down`), not copy.
        stripped = MAP_KEY_RE.sub("", line, count=1) if MAP_KEY_RE.match(line) else line
        for m in STR_RE.finditer(stripped):
            literal = m.group(2)
            if is_violation(literal, line):
                found.append(f"{name}:{lineno}: {literal!r}")
    return found


def check_keys() -> list[str]:
    """Every key a t() call asks for must exist - or be a plural base with .one/.other.

    A typo'd key renders the key name itself to the player ("board.reveal_cards") instead of
    throwing, so no test fails and the screen is quietly wrong. That is worth a check of its own.
    """
    import json

    catalogue = set(json.loads((I18N_DIR / "en.json").read_text()))
    problems: list[str] = []
    for name in COMPLETE_FILES:
        path = WEB / name
        if not path.exists():
            continue
        for lineno, line in enumerate(path.read_text().splitlines(), start=1):
            for key in T_CALL_RE.findall(line):
                if key in catalogue:
                    continue
                if (I18N_DIR / "en.json").exists() and f"{key}.one" in catalogue:
                    continue
                problems.append(f"{name}:{lineno}: t('{key}') is not in the catalogue")
    return problems


def collect() -> list[str]:
    """The one place violations are gathered. main() and --self-test both call this, so
    breaking the aggregation breaks the self-test too - which the previous version missed:
    it called scan_file() directly and passed while main() iterated nothing."""
    out: list[str] = []
    for name in COMPLETE_FILES:
        out.extend(scan_file(name))
    out.extend(check_keys())
    return out


def main(argv: list[str]) -> int:
    if "--self-test" in argv:
        # The first version of this self-test only checked the predicate and that the files
        # exist, so it passed while main() iterated an empty list - the very bug it was meant
        # to catch. It now runs the REAL scan over a synthetic file, so it proves the whole
        # path end to end: file read, literal detection, violation reported.
        probe = WEB / "__selftest_probe.js"
        try:
            probe.write_text(
                "const any = 'This planted sentence must be caught';\n"
                "const ok = t('board.someone');\n"
                "const cls = 'ghost small lobby-remove';\n"
            )
            COMPLETE_FILES.append(probe.name)
            try:
                found = collect()
            finally:
                COMPLETE_FILES.remove(probe.name)
        finally:
            probe.unlink(missing_ok=True)
        caught = len(found) == 1 and "planted sentence" in found[0]
        no_t = not any("board.someone" in f for f in found)
        cls_ok = not any("ghost small" in f for f in found)
        on_disk = all((WEB / n).exists() for n in COMPLETE_FILES)
        if not (caught and no_t and cls_ok and on_disk):
            print(
                "self-test FAILED "
                f"(caught planted={caught}, ignores catalogue read={no_t}, "
                f"ignores class list={cls_ok}, files present={on_disk})"
            )
            return 1
        print(f"self-test ok: real scan catches a plant; {len(COMPLETE_FILES)} files present")
        return 0

    findings = collect()
    violations = [f for f in findings if " is not in the catalogue" not in f]
    keys = [f for f in findings if " is not in the catalogue" in f]
    for v in violations + keys:
        print(v)
    if violations or keys:
        if violations:
            print(f"\n{len(violations)} bare sentence(s) in catalogued files")
        if keys:
            print(f"{len(keys)} t() call(s) naming a key the catalogue does not have")
        return 1
    print(f"clean: {len(COMPLETE_FILES)} catalogued files, no bare sentences, all t() keys resolve")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
