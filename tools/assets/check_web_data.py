#!/usr/bin/env python3
"""Verify the embedded UI data files that the browser needs at runtime.

This exists because a `.gitignore` pattern once excluded `web/data/` from git,
so the files existed in a worktree but not in a fresh checkout: the UI silently
degraded to fallback card labels and silence. Fail loudly instead.

`audio.json` is v2: one canonical event list answered by one `classic` set, plus the
home-screen playlist at the document root. The validator resolves every file against
disk, because a manifest that names a clip nobody shipped is exactly the silence this
script is here to catch. It pins the set count - the playlist used to live inside the
`refresh` set, so cutting that set silently deleted the menu music - but deliberately
does not count `web/sounds/`: the 78 unreferenced refresh cues were archived to
`assets/sounds-archive/`, so the contract is that every **named** clip exists, not that
the directory holds a particular number of files.
"""
from __future__ import annotations

import json
import pathlib
import sys

from build_audio_manifest import EVENTS

ROOT = pathlib.Path(__file__).resolve().parents[2]
WEB = ROOT / "src/regicide/server/web"

SETS = ("classic",)


def audio_problems(manifest: dict) -> list[str]:
    problems: list[str] = []
    if manifest.get("version") != 2:
        problems.append(f"audio.json version {manifest.get('version')!r}, want 2")
    if not isinstance(manifest.get("rev"), str) or not manifest["rev"]:
        problems.append("audio.json has no rev")
    sets = manifest.get("sets") or {}
    if list(sets) != list(SETS):
        problems.append(f"audio.json sets {list(sets)!r}, want exactly {list(SETS)!r}")
    for name in SETS:
        if name not in sets:
            problems.append(f"audio.json has no {name} set")
    if manifest.get("defaultSet") not in sets:
        problems.append(f"audio.json defaultSet {manifest.get('defaultSet')!r} is not a set")

    for name in SETS:
        answered = (sets.get(name) or {}).get("events") or {}
        for event in EVENTS:
            if event not in answered:
                problems.append(f"audio.json {name} set does not answer {event}")
    problems += classic_problems((sets.get("classic") or {}).get("events") or {})
    problems += menu_problems(manifest.get("menu") or {})
    return problems


def classic_problems(events: dict) -> list[str]:
    """`classic` keeps 1.1.1's array-of-files shape: one or two takes, each a bare name
    in web/sfx/ or - for the two kept Pixabay tracks - a path under web/sounds/."""
    problems = []
    for event, files in events.items():
        if not isinstance(files, list) or not files:
            problems.append(f"audio.json classic {event} is not a list of files")
            continue
        for name in files:
            if name.startswith("sounds/"):
                if not (WEB / name).exists():
                    problems.append(f"audio.json classic {event} points at missing {name}")
            elif not (WEB / "sfx" / name).exists():
                problems.append(f"audio.json classic {event} points at missing sfx/{name}")
    return problems


def menu_problems(menu: dict) -> list[str]:
    """The playlist is top-level state, not a set: it survives whatever sets exist."""
    problems: list[str] = []
    if menu.get("mode") != "playlist":
        problems.append(f"audio.json menu mode {menu.get('mode')!r}, want 'playlist'")
    volume, pause = menu.get("volume"), menu.get("pauseMs")
    if not isinstance(volume, (int, float)) or not 0 < volume <= 0.5:
        problems.append(f"audio.json menu volume {volume!r}, want 0 < volume <= 0.5")
    if not isinstance(pause, (int, float)) or not 0 <= pause <= 15000:
        problems.append(f"audio.json menu pauseMs {pause!r}, want 0..15000")

    tracks = menu.get("tracks") or []
    if not tracks:
        problems.append("audio.json menu has no tracks")
    ids = [track.get("id") for track in tracks]
    if len(set(ids)) != len(ids):
        problems.append("audio.json menu track ids are not unique")
    for track in tracks:
        path = str(track.get("file", ""))
        if not path.startswith("sounds/"):
            problems.append(f"audio.json menu track {track.get('id')} is not under sounds/: {path}")
        elif not (WEB / path).exists():
            problems.append(f"audio.json menu track {track.get('id')} points at missing {path}")
        if not track.get("label"):
            problems.append(f"audio.json menu track {track.get('id')} has no label")
    return problems


def main() -> int:
    problems: list[str] = []

    cardtext = WEB / "data/cardtext.json"
    if not cardtext.exists():
        problems.append("missing data/cardtext.json")
    else:
        cards = json.loads(cardtext.read_text()).get("cards", {})
        if len(cards) != 54:
            problems.append(f"cardtext.json has {len(cards)} cards, want 54")
        for cid, entry in cards.items():
            for field in ("title", "value", "power", "note"):
                if not entry.get(field):
                    problems.append(f"cardtext.json {cid} missing {field}")

    audio = WEB / "data/audio.json"
    if not audio.exists():
        problems.append("missing data/audio.json")
    else:
        problems += audio_problems(json.loads(audio.read_text()))

    for required in ("index.html", "app.js", "style.css", "cards.js", "audio.js",
                     "img/pokemon/back.webp", "img/pokemon/manifest.json"):
        if not (WEB / required).exists():
            problems.append(f"missing {required}")

    if problems:
        for p in problems:
            print("FAIL: " + p, file=sys.stderr)
        return 1
    print(f"web data: cardtext 54/54, audio manifest v2 ({len(SETS)} set x {len(EVENTS)} events, "
          "menu playlist), required assets present")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
