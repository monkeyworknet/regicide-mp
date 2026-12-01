#!/usr/bin/env python3
"""Generate web/i18n/en-XA.json — the pseudo-locale that proves extraction is finished.

It also generates web/i18n/en.js, the bundled English catalogue: en.json stays the source
of truth, and the module is emitted from it so the runtime can answer English
synchronously — no fetch, and no JSON import attribute, which browsers do not all support.

Every vowel in a catalogue string is accented and every string is padded by about 30 %,
so text that still reads as plain English on screen is text that never came through the
catalogue. That is the whole point of shipping it: coverage can be checked with no
translator, no second language and no promise about a language nobody has committed to.

The placeholder names inside `{...}` are left byte-identical. `{count}` has to keep
matching the `count` parameter, or the pseudo-locale would break the messages it is
supposed to be checking.

The input is always en.json and the outputs are always derived from it, so a run is
idempotent by construction: a second run rewrites the same bytes. `--check` verifies the
committed files without writing them.
"""
from __future__ import annotations

import argparse
import json
import math
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
I18N = ROOT / "src/regicide/server/web/i18n"
SOURCE = I18N / "en.json"
OUT = I18N / "en-XA.json"
EN_MODULE = I18N / "en.js"

# The bundled catalogue is a generated file that lives in the source tree, so its header
# has to say so: an edit here is overwritten by the next run of this script.
EN_HEADER = (
    "// Generated from en.json by tools/assets/build_pseudo_locale.py.\n"
    "// Do not hand-edit: edit en.json and regenerate.\n"
)

# Single-character accents, so the accented string keeps the source's length and the pad
# is a real 30 % of what the layout has to hold.
VOWELS = {
    "a": "á", "e": "é", "i": "í", "o": "ó", "u": "ú",
    "A": "Á", "E": "É", "I": "Í", "O": "Ó", "U": "Ú",
}
PAD = "·"
PAD_RATIO = 0.30
PLACEHOLDER = re.compile(r"\{[^{}]*\}")


def accent(chunk: str) -> str:
    return "".join(VOWELS.get(ch, ch) for ch in chunk)


def pseudolocalise(text: str) -> str:
    """Accent every vowel outside a placeholder, then pad the string by ~30 %."""
    parts: list[str] = []
    pos = 0
    for match in PLACEHOLDER.finditer(text):
        parts.append(accent(text[pos:match.start()]))
        parts.append(match.group(0))
        pos = match.end()
    parts.append(accent(text[pos:]))
    return "".join(parts) + PAD * max(1, math.ceil(len(text) * PAD_RATIO))


def english_module(source: dict[str, str]) -> str:
    """en.js is `export default` plus en.json, so the runtime imports English as a module."""
    entries = json.dumps(source, indent=1, ensure_ascii=False, sort_keys=True)
    return f"{EN_HEADER}export default {entries};\n"


def build(check: bool) -> int:
    source = json.loads(SOURCE.read_text())
    translated = {}
    for key, value in sorted(source.items()):
        if not isinstance(value, str):
            print(f"en.json {key} is not a string", file=sys.stderr)
            return 1
        translated[key] = pseudolocalise(value)
    outputs = {
        OUT: json.dumps(translated, indent=1, ensure_ascii=False, sort_keys=True) + "\n",
        EN_MODULE: english_module(source),
    }

    if check:
        for path, text in outputs.items():
            current = path.read_text() if path.exists() else ""
            if current != text:
                print(f"{path.name} is stale: regenerate with tools/assets/build_pseudo_locale.py", file=sys.stderr)
                return 1
            print(f"{path.name} ok ({len(source)} strings from en.json)")
        return 0

    for path, text in outputs.items():
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)
    print(f"en-XA.json: {len(translated)} strings from en.json, vowels accented, padded {int(PAD_RATIO * 100)} %")
    print(f"en.js: {len(source)} strings from en.json, bundled for the runtime")
    return 0


if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    ap.add_argument("--check", action="store_true")
    raise SystemExit(build(ap.parse_args().check))
