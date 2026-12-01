#!/usr/bin/env python3
"""Generate web/data/audio.json — one `classic` set answering one canonical event list,
plus the home-screen playlist at the document root.

The pick list lives here and the clips live on disk: every file named below is
resolved against `web/sfx/` (bare Ogg names) or `web/sounds/` (the four surviving Pixabay
tracks: two menu tracks, the victory fanfare and the loss stinger) before anything is
written, so the manifest cannot point at a clip that is not shipped. Rerun this after
adding or replacing a clip; `tools/assets/check_web_data.py` is the gate's half of the
same contract.

`rev` is the client's cache-buster (`?v=<rev>`), so it must change when a clip's bytes
change and stay put when they do not: it is bumped to today's date only when the
`clipDigest` over every clip in `web/sounds/` differs from the one in the file already
committed. The 78 unreferenced refresh cues were archived to `assets/sounds-archive/` in
this release, so `web/sounds/` holds exactly the four clips named below and the digest is
over those four.
"""
from __future__ import annotations

import datetime
import hashlib
import json
import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
WEB = ROOT / "src/regicide/server/web"
SFX = WEB / "sfx"
SOUNDS = WEB / "sounds"
OUT = WEB / "data/audio.json"

# The one event vocabulary. The set answers all of it, so it cannot drift out of
# coverage when a call site or a pick changes.
EVENTS = (
    "play", "setup", "draw", "suffer", "combo", "shield", "heal", "damage",
    "damage_double", "enemy_attack", "enemy_reveal", "tier", "defeat", "recruit",
    "jester_flip", "turn_end", "yield", "win", "lose", "leaderboard",
)

# classic: event -> the 1.1.1 Ogg takes, bare names in web/sfx/. Frozen: this is the
# game's mix again after the listening pass, so it sounds exactly like 1.1.1. Three
# answers repeat a cue on purpose (plan §1) — damage_double, enemy_reveal and recruit
# re-use a neighbour's file rather than invent a cue the old mix never had. Do not "fix"
# them. `win` and `lose` are the two Pixabay tracks the operator kept, so they name
# files under web/sounds/ instead of web/sfx/.
CLASSIC = {
    "play": ["card_flip_table_01.ogg", "card_place_wood_01.ogg"],
    "setup": ["shuffle_riffle_01.ogg", "card_deal_01.ogg"],
    "draw": ["card_draw_fast_01.ogg"],
    "suffer": ["card_flip_01.ogg"],
    "combo": ["synth_combo.ogg"],
    "shield": ["synth_shield.ogg"],
    "heal": ["heal_01.ogg"],
    "damage": ["hit_light_01.ogg"],
    "damage_double": ["hit_light_01.ogg"],
    "enemy_attack": ["synth_enemy_attack.ogg"],
    "enemy_reveal": ["card_reveal_rare.ogg"],
    "tier": ["synth_tier.ogg"],
    "defeat": ["synth_defeat.ogg"],
    "recruit": ["card_reveal_rare.ogg"],
    "jester_flip": ["synth_jester.ogg"],
    "turn_end": ["turn_start.ogg"],
    "yield": ["synth_ui_click.ogg"],
    "win": ["sounds/track__victory-bell-fanfare.mp3"],
    "lose": ["sounds/track__the-piper-stinger.mp3"],
    "leaderboard": ["slot_win_small_01.ogg"],
}

# The home-screen playlist, in play order. Both tracks are Pixabay picks (see docs/CREDITS.md).
MENU_TRACKS = (
    ("menu_1", "Embers on the Flagstone", "track__embers-on-the-flagstone.mp3"),
    ("menu_2", "The Happy Whistler", "track__the-happy-whistler.mp3"),
)

# Set loudness trim, set by ear in the listening pass rather than by a formula. The
# playlist sits under the game at 0.20 — raised from 0.15 in the 2026-12-01 listening
# pass, where the tracks were too quiet to hear over the menu's own ambience.
CLASSIC_GAIN = 1.0
MENU_VOLUME = 0.20
MENU_PAUSE_MS = 4000


def clip_digest() -> str:
    """sha256 over every clip's name and bytes in web/sounds/ - the shipped library, not
    the archive - so a replaced clip is a new digest and an untouched library regenerates
    byte-identical output."""
    digest = hashlib.sha256()
    for path in sorted(SOUNDS.glob("*.mp3")):
        digest.update(path.name.encode())
        digest.update(hashlib.sha256(path.read_bytes()).digest())
    return digest.hexdigest()


def previous() -> dict:
    try:
        return json.loads(OUT.read_text())
    except (OSError, ValueError):
        return {}


def clip_paths() -> list[str]:
    """Every path the manifest names, in the form check_web_data.py resolves against web/."""
    return [f"sfx/{name}" if not name.startswith("sounds/") else name
            for event in EVENTS for name in CLASSIC[event]]


def build() -> dict:
    if set(CLASSIC) != set(EVENTS):
        raise SystemExit("audio.json: classic picks do not answer the canonical event list")
    named = clip_paths() + [f"sounds/{file}" for _id, _label, file in MENU_TRACKS]
    missing = [path for path in named if not (WEB / path).exists()]
    if missing:
        raise SystemExit("audio.json: missing clip(s): " + ", ".join(sorted(set(missing))))

    return {
        "version": 2,
        "rev": "",  # filled by main()
        "defaultSet": "classic",
        "clipDigest": clip_digest(),
        "menu": {
            "mode": "playlist",
            "volume": MENU_VOLUME,
            "pauseMs": MENU_PAUSE_MS,
            "tracks": [{"id": tid, "label": label, "file": f"sounds/{file}"}
                       for tid, label, file in MENU_TRACKS],
        },
        "sets": {
            "classic": {
                "label": "Classic",
                "gain": CLASSIC_GAIN,
                "events": {event: CLASSIC[event] for event in EVENTS},
            },
        },
    }


def main() -> int:
    manifest = build()
    old = previous()
    if old.get("clipDigest") == manifest["clipDigest"] and old.get("rev"):
        manifest["rev"] = old["rev"]
    else:
        manifest["rev"] = datetime.date.today().isoformat()
    OUT.write_text(json.dumps(manifest, indent=1) + "\n")

    clips = sorted(SOUNDS.glob("*.mp3"))
    used = {path for path in clip_paths() if path.startswith("sounds/")}
    used |= {track["file"] for track in manifest["menu"]["tracks"]}
    print(f"audio.json: 1 set (classic) x {len(EVENTS)} events + menu playlist, "
          f"rev {manifest['rev']}, {len(clips)} clips in web/sounds/ "
          f"({len(used)} named)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
