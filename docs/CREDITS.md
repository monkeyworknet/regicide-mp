# CREDITS & asset provenance

Every asset committed to this repository must appear in the table below. `scripts/gate.sh` checks that
each committed asset path is listed here (`tools/assets/check_credits.sh`).

## Required attributions (in-app Credits screen + this file)

- **Dicier** typeface (Speak the Sky, CC BY 4.0) is **not bundled** in this build. It is kept as an
  option for a future pass; if reintroduced, re-add the attribution above the provenance table.
- **Crisp Cards — Free Sampler** sound effects, from <https://anipixels.itch.io/crisp-cards>. Embedded in
  this game only; the sample pack itself is not redistributed as a pack.
- **Regicide** © Badgers from Mars. **Designer:** Andy Richdale, Luke Badger and Paul Abrahams.
  **Artist:** D.J. Phillips. **Publisher:** Badgers from Mars. This is an unofficial,
  non-commercial fan implementation of the published rules. The published deck's card art is
  credited in the app as Sketchgoblin (the art supplied for this build).
  The **Official** card set is the published deck's art, cut from the publisher's uncut sheet, used
  here for a non-commercial fan build; it is not redistributed as a printable deck.
- **Pokémon** © Nintendo / Game Freak / Creatures Inc. The "RageIced" card sheets are a fan re-theme by
  Wil Su (v2023-04-25); the sheets state personal, non-commercial use only and redistribution only if
  unmodified.
- **Regicide rulebook** text (`docs/research/rules-raw.txt`) — quoted for rule verification only.
- **Material Design Icons** (Apache 2.0, Pictogrammers): the table reveal's crossed-swords
  (`sword-cross`) and shield (`shield`) glyphs are embedded as SVG paths in `web/app.js`.
  No icon font or image file is committed.

## Committed asset provenance

Every file below is in git and appears here; `tools/assets/check_credits.sh` enforces it. Regenerate with `python3 tools/assets/gen_credits.py`.

### Sound library (`web/sounds/`) and archive (`assets/sounds-archive/`)

The refresh cues are converted from seven CC0 packs (mono, 44.1 kHz, peak-normalised to -3 dBFS); the pack name is kept as the file prefix, so a clip's origin survives being copied into the game. Those 78 cues are **archived** under `assets/sounds-archive/` for 1.1.2 - the listening pass kept the 1.1.1 mix, so they ship in no build and are served by nothing; they stay in the repository so the operator can bring one back. The home-screen playlist, the victory fanfare and the game-over stinger are four Pixabay tracks under the **Pixabay Content Licence**, which is not CC0: the game may use them and need not credit them, but the licence forbids redistributing the audio on a standalone basis. They ship inside this build only, never as a downloadable sound library of their own.

| Prefix | Pack | Author | Licence | Source |
|---|---|---|---|---|
| `casino-audio__*` | Casino Audio | Kenney | CC0 1.0 (public domain) | https://kenney.nl/assets/casino-audio |
| `impact-sounds__*` | Impact Sounds | Kenney | CC0 1.0 (public domain) | https://kenney.nl/assets/impact-sounds |
| `interface-sounds__*` | Interface Sounds | Kenney | CC0 1.0 (public domain) | https://kenney.nl/assets/interface-sounds |
| `music-jingles__*` | Music Jingles | Kenney | CC0 1.0 (public domain) | https://kenney.nl/assets/music-jingles |
| `rpg-audio__*` | RPG Audio | Kenney | CC0 1.0 (public domain) | https://kenney.nl/assets/rpg-audio |
| `oga-rpg-pack__*` | RPG Sound Pack | artisticdude | CC0 1.0 (public domain) | https://opengameart.org/content/rpg-sound-pack |
| `oga-levelup-powerup__*` | Level Up / Power Up / Coin Get | wobbleboxx | CC0 1.0 (public domain) | https://opengameart.org/content/level-up-power-up-coin-get-13-sounds |
| `track__embers-on-the-flagstone.mp3` | Embers on the Flagstone | kaazoom | Pixabay Content Licence — not CC0: no attribution is required, but the licence forbids redistributing the audio on a standalone basis | https://pixabay.com/sound-effects/musical-embers-on-the-flagstone-30-sec-edit-medieval-tavern-rpg-game-music-616108/ |
| `track__the-happy-whistler.mp3` | The Happy Whistler | kaazoom | Pixabay Content Licence — not CC0: no attribution is required, but the licence forbids redistributing the audio on a standalone basis | https://pixabay.com/sound-effects/musical-the-happy-whistler-30-sec-edit-532434/ |
| `track__victory-bell-fanfare.mp3` | Victory Bell Success Fanfare | emand_edroff | Pixabay Content Licence — not CC0: no attribution is required, but the licence forbids redistributing the audio on a standalone basis | https://pixabay.com/sound-effects/musical-victory-bell-success-fanfare-576275/ |
| `track__the-piper-stinger.mp3` | The Piper Stinger | kaazoom | Pixabay Content Licence — not CC0: no attribution is required, but the licence forbids redistributing the audio on a standalone basis | https://pixabay.com/sound-effects/musical-the-piper-stinger-rpg-music-medieval-lute-638377/ |

| File | Source | Attribution / constraint |
|---|---|---|
| `assets/sounds-archive/casino-audio__card-fan-1.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-fan-2.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-place-1.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-place-2.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-place-3.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-shove-1.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-shove-2.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-shove-3.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-shove-4.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-shuffle.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-slide-1.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-slide-2.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-slide-3.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-slide-4.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-slide-5.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-slide-6.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__card-slide-8.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__cards-pack-take-out-1.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/casino-audio__chip-lay-1.mp3` | `Casino Audio`, Kenney (https://kenney.nl/assets/casino-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactBell_heavy_000.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactBell_heavy_001.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactMetal_light_000.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactMetal_light_002.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactMetal_medium_000.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactPlank_medium_000.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactPlate_heavy_000.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactPlate_light_000.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactPlate_medium_001.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactPunch_heavy_000.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactPunch_heavy_001.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactPunch_heavy_002.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactPunch_medium_000.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactSoft_heavy_000.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactSoft_heavy_001.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactSoft_heavy_002.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactSoft_heavy_003.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactWood_heavy_000.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactWood_heavy_001.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactWood_light_000.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/impact-sounds__impactWood_light_002.mp3` | `Impact Sounds`, Kenney (https://kenney.nl/assets/impact-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/interface-sounds__confirmation_002.mp3` | `Interface Sounds`, Kenney (https://kenney.nl/assets/interface-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/music-jingles__jingles_PIZZI00.mp3` | `Music Jingles`, Kenney (https://kenney.nl/assets/music-jingles) | CC0 1.0 (public domain) |
| `assets/sounds-archive/music-jingles__jingles_PIZZI04.mp3` | `Music Jingles`, Kenney (https://kenney.nl/assets/music-jingles) | CC0 1.0 (public domain) |
| `assets/sounds-archive/music-jingles__jingles_PIZZI05.mp3` | `Music Jingles`, Kenney (https://kenney.nl/assets/music-jingles) | CC0 1.0 (public domain) |
| `assets/sounds-archive/music-jingles__jingles_PIZZI10.mp3` | `Music Jingles`, Kenney (https://kenney.nl/assets/music-jingles) | CC0 1.0 (public domain) |
| `assets/sounds-archive/music-jingles__jingles_PIZZI16.mp3` | `Music Jingles`, Kenney (https://kenney.nl/assets/music-jingles) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-levelup-powerup__Downer01.mp3` | `Level Up / Power Up / Coin Get`, wobbleboxx (https://opengameart.org/content/level-up-power-up-coin-get-13-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-levelup-powerup__Upper01.mp3` | `Level Up / Power Up / Coin Get`, wobbleboxx (https://opengameart.org/content/level-up-power-up-coin-get-13-sounds) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__armor-light.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__beads.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__chainmail1.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__chainmail2.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__coin2.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__coin3.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__giant1.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__magic1.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__metal-ringing.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__metal-small2.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__spell.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__swing.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__swing2.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__swing3.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__sword-unsheathe.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/oga-rpg-pack__sword-unsheathe2.mp3` | `RPG Sound Pack`, artisticdude (https://opengameart.org/content/rpg-sound-pack) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__bookClose.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__bookFlip1.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__bookFlip2.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__bookFlip3.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__chop.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__creak1.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__doorClose_3.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__dropLeather.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__handleCoins.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__handleCoins2.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__handleSmallLeather.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__knifeSlice.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__knifeSlice2.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `assets/sounds-archive/rpg-audio__metalPot1.mp3` | `RPG Audio`, Kenney (https://kenney.nl/assets/rpg-audio) | CC0 1.0 (public domain) |
| `src/regicide/server/web/data/audio.json` | generated by `tools/assets/build_audio_manifest.py` | our own work |
| `src/regicide/server/web/data/cardtext.json` | generated by `tools/assets/gen_cardtext.py` | our own work |
| `src/regicide/server/web/data/themes.json` | our own work | authored |
| `src/regicide/server/web/img/8bit/10c.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/10d.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/10h.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/10s.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/2c.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/2d.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/2h.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/2s.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/3c.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/3d.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/3h.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/3s.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/4c.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/4d.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/4h.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/4s.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/5c.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/5d.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/5h.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/5s.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/6c.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/6d.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/6h.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/6s.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/7c.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/7d.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/7h.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/7s.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/8c.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/8d.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/8h.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/8s.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/9c.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/9d.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/9h.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/9s.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/ac.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/ad.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/ah.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/as.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/j1.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/j2.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/jc.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/jd.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/jh.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/js.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/kc.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/kd.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/kh.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/ks.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/qc.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/qd.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/qh.webp` | our own work | authored |
| `src/regicide/server/web/img/8bit/qs.webp` | our own work | authored |
| `src/regicide/server/web/img/backs/8bit.webp` | `artifacts/Card_Game_GFX.zip` card backs → WebP | supplied for this non-commercial fan build — card back |
| `src/regicide/server/web/img/backs/black.webp` | `artifacts/Card_Game_GFX.zip` card backs → WebP | supplied for this non-commercial fan build — card back |
| `src/regicide/server/web/img/backs/blue.webp` | `artifacts/Card_Game_GFX.zip` card backs → WebP | supplied for this non-commercial fan build — card back |
| `src/regicide/server/web/img/backs/casino-blue.webp` | `artifacts/Card_Game_GFX.zip` card backs → WebP | supplied for this non-commercial fan build — card back |
| `src/regicide/server/web/img/backs/casino-red.webp` | `artifacts/Card_Game_GFX.zip` card backs → WebP | supplied for this non-commercial fan build — card back |
| `src/regicide/server/web/img/backs/green.webp` | `artifacts/Card_Game_GFX.zip` card backs → WebP | supplied for this non-commercial fan build — card back |
| `src/regicide/server/web/img/backs/orange.webp` | `artifacts/Card_Game_GFX.zip` card backs → WebP | supplied for this non-commercial fan build — card back |
| `src/regicide/server/web/img/backs/purple.webp` | `artifacts/Card_Game_GFX.zip` card backs → WebP | supplied for this non-commercial fan build — card back |
| `src/regicide/server/web/img/backs/red.webp` | `artifacts/Card_Game_GFX.zip` card backs → WebP | supplied for this non-commercial fan build — card back |
| `src/regicide/server/web/img/brand/crown.svg` | our own work | authored |
| `src/regicide/server/web/img/brand/jester-cap.svg` | our own work | authored |
| `src/regicide/server/web/img/furniture/chip_black.webp` | `artifacts/Card_Game_GFX.zip` dice/chips → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/furniture/chip_blue.webp` | `artifacts/Card_Game_GFX.zip` dice/chips → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/furniture/chip_green.webp` | `artifacts/Card_Game_GFX.zip` dice/chips → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/furniture/chip_orange.webp` | `artifacts/Card_Game_GFX.zip` dice/chips → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/furniture/chip_purple.webp` | `artifacts/Card_Game_GFX.zip` dice/chips → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/furniture/chip_red.webp` | `artifacts/Card_Game_GFX.zip` dice/chips → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/furniture/chip_white.webp` | `artifacts/Card_Game_GFX.zip` dice/chips → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/furniture/die_1.webp` | `artifacts/Card_Game_GFX.zip` dice/chips → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/jokers/banner.webp` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/jokers/bower.webp` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/jokers/card-table.webp` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/jokers/crown.webp` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/jokers/ditto.webp` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/jokers/index.json` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/jokers/jester.webp` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/jokers/official.webp` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/jokers/porygon.webp` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/jokers/puppet.webp` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/jokers/ribbon.webp` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/jokers/shadow.webp` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/jokers/staff.webp` | `tools/assets/build_joker_set.py` (supplied joker card + deck joker art + a 4 x 4 reference sheet) | joker designs belong to their own publishers (Dreamstime stock preview, Bicycle, etc.); private, non-commercial use |
| `src/regicide/server/web/img/official/10c.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/10d.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/10h.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/10s.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/2c.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/2d.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/2h.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/2s.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/3c.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/3d.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/3h.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/3s.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/4c.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/4d.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/4h.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/4s.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/5c.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/5d.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/5h.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/5s.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/6c.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/6d.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/6h.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/6s.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/7c.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/7d.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/7h.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/7s.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/8c.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/8d.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/8h.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/8s.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/9c.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/9d.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/9h.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/9s.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/ac.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/ad.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/ah.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/as.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/back.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build — card back |
| `src/regicide/server/web/img/official/j1.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/j2.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/jc.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/jd.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/jh.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/js.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/kc.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/kd.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/kh.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/ks.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/qc.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/qd.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/qh.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/official/qs.webp` | `artifacts/reg-official.png` (uncut 9 x 6 sheet) and `artifacts/reg-official-back.png` → `tools/assets/build_official.py` → WebP | official Regicide card art © Badgers from Mars, art by Sketchgoblin; non-commercial fan build |
| `src/regicide/server/web/img/pokemon/10c.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/10d.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/10h.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/10s.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/2c.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/2d.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/2h.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/2s.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/3c.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/3d.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/3h.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/3s.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/4c.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/4d.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/4h.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/4s.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/5c.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/5d.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/5h.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/5s.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/6c.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/6d.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/6h.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/6s.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/7c.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/7d.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/7h.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/7s.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/8c.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/8d.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/8h.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/8s.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/9c.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/9d.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/9h.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/9s.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/ac.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/ad.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/ah.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/as.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/back.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial — card back |
| `src/regicide/server/web/img/pokemon/j1.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/j2.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/jc.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/jd.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/jh.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/js.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/kc.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/kd.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/kh.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/ks.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/manifest.json` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/qc.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/qd.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/qh.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/pokemon/qs.webp` | `artifacts/Pokemon_RageIced_*_of_4.pdf` → `pdfimages` → WebP | fan re-theme by Wil Su; Pokémon © Nintendo/Game Freak/Creatures; private, non-commercial |
| `src/regicide/server/web/img/simple/10c.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/10d.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/10h.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/10s.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/2c.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/2d.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/2h.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/2s.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/3c.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/3d.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/3h.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/3s.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/4c.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/4d.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/4h.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/4s.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/5c.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/5d.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/5h.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/5s.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/6c.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/6d.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/6h.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/6s.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/7c.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/7d.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/7h.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/7s.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/8c.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/8d.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/8h.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/8s.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/9c.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/9d.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/9h.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/9s.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/ac.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/ad.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/ah.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/as.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/j1.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/j2.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/jc.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/jd.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/jh.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/js.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/kc.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/kd.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/kh.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/ks.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/qc.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/qd.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/qh.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/img/simple/qs.webp` | `artifacts/Card_Game_GFX.zip` → WebP | supplied for this non-commercial fan build |
| `src/regicide/server/web/sfx/card_deal_01.ogg` | `artifacts/CrispCards_Free_Sampler.zip` → `OGG/` | Crisp Cards sampler licence: embed-only, no pack redistribution; credit Anipixels |
| `src/regicide/server/web/sfx/card_draw_fast_01.ogg` | `artifacts/CrispCards_Free_Sampler.zip` → `OGG/` | Crisp Cards sampler licence: embed-only, no pack redistribution; credit Anipixels |
| `src/regicide/server/web/sfx/card_flip_01.ogg` | `artifacts/CrispCards_Free_Sampler.zip` → `OGG/` | Crisp Cards sampler licence: embed-only, no pack redistribution; credit Anipixels |
| `src/regicide/server/web/sfx/card_flip_table_01.ogg` | `artifacts/CrispCards_Free_Sampler.zip` → `OGG/` | Crisp Cards sampler licence: embed-only, no pack redistribution; credit Anipixels |
| `src/regicide/server/web/sfx/card_place_wood_01.ogg` | `artifacts/CrispCards_Free_Sampler.zip` → `OGG/` | Crisp Cards sampler licence: embed-only, no pack redistribution; credit Anipixels |
| `src/regicide/server/web/sfx/card_reveal_rare.ogg` | `artifacts/CrispCards_Free_Sampler.zip` → `OGG/` | Crisp Cards sampler licence: embed-only, no pack redistribution; credit Anipixels |
| `src/regicide/server/web/sfx/heal_01.ogg` | `artifacts/CrispCards_Free_Sampler.zip` → `OGG/` | Crisp Cards sampler licence: embed-only, no pack redistribution; credit Anipixels |
| `src/regicide/server/web/sfx/hit_light_01.ogg` | `artifacts/CrispCards_Free_Sampler.zip` → `OGG/` | Crisp Cards sampler licence: embed-only, no pack redistribution; credit Anipixels |
| `src/regicide/server/web/sfx/shuffle_riffle_01.ogg` | `artifacts/CrispCards_Free_Sampler.zip` → `OGG/` | Crisp Cards sampler licence: embed-only, no pack redistribution; credit Anipixels |
| `src/regicide/server/web/sfx/slot_win_small_01.ogg` | `artifacts/CrispCards_Free_Sampler.zip` → `OGG/` | Crisp Cards sampler licence: embed-only, no pack redistribution; credit Anipixels |
| `src/regicide/server/web/sfx/synth_combo.ogg` | synthesised by `tools/assets/synth_sfx.py` | our own work (numpy → ffmpeg) |
| `src/regicide/server/web/sfx/synth_defeat.ogg` | synthesised by `tools/assets/synth_sfx.py` | our own work (numpy → ffmpeg) |
| `src/regicide/server/web/sfx/synth_enemy_attack.ogg` | synthesised by `tools/assets/synth_sfx.py` | our own work (numpy → ffmpeg) |
| `src/regicide/server/web/sfx/synth_jester.ogg` | synthesised by `tools/assets/synth_sfx.py` | our own work (numpy → ffmpeg) |
| `src/regicide/server/web/sfx/synth_shield.ogg` | synthesised by `tools/assets/synth_sfx.py` | our own work (numpy → ffmpeg) |
| `src/regicide/server/web/sfx/synth_tier.ogg` | synthesised by `tools/assets/synth_sfx.py` | our own work (numpy → ffmpeg) |
| `src/regicide/server/web/sfx/synth_ui_click.ogg` | synthesised by `tools/assets/synth_sfx.py` | our own work (numpy → ffmpeg) |
| `src/regicide/server/web/sfx/turn_start.ogg` | `artifacts/CrispCards_Free_Sampler.zip` → `OGG/` | Crisp Cards sampler licence: embed-only, no pack redistribution; credit Anipixels |
| `src/regicide/server/web/sfx/victory.ogg` | `artifacts/CrispCards_Free_Sampler.zip` → `OGG/` | Crisp Cards sampler licence: embed-only, no pack redistribution; credit Anipixels |
| `src/regicide/server/web/sounds/track__embers-on-the-flagstone.mp3` | Pixabay — Embers on the Flagstone, kaazoom (https://pixabay.com/sound-effects/musical-embers-on-the-flagstone-30-sec-edit-medieval-tavern-rpg-game-music-616108/) | Pixabay Content Licence — not CC0: no attribution is required, but the licence forbids redistributing the audio on a standalone basis |
| `src/regicide/server/web/sounds/track__the-happy-whistler.mp3` | Pixabay — The Happy Whistler, kaazoom (https://pixabay.com/sound-effects/musical-the-happy-whistler-30-sec-edit-532434/) | Pixabay Content Licence — not CC0: no attribution is required, but the licence forbids redistributing the audio on a standalone basis |
| `src/regicide/server/web/sounds/track__the-piper-stinger.mp3` | Pixabay — The Piper Stinger, kaazoom (https://pixabay.com/sound-effects/musical-the-piper-stinger-rpg-music-medieval-lute-638377/) | Pixabay Content Licence — not CC0: no attribution is required, but the licence forbids redistributing the audio on a standalone basis |
| `src/regicide/server/web/sounds/track__victory-bell-fanfare.mp3` | Pixabay — Victory Bell Success Fanfare, emand_edroff (https://pixabay.com/sound-effects/musical-victory-bell-success-fanfare-576275/) | Pixabay Content Licence — not CC0: no attribution is required, but the licence forbids redistributing the audio on a standalone basis |

## Not committed

`artifacts/` (61 MB of source PDFs and zips) is gitignored; worktrees symlink it. Regenerate derived assets with the scripts in `tools/assets/`.

## Fan-asset rule

This is an unofficial, non-commercial fan build: nothing here is sold, and no rights in the game,
its name, its rules or its art are claimed. The Pokémon re-theme is the most constrained asset in
the tree — its source sheets allow personal, non-commercial use only. Deleting `web/img/pokemon/`,
the `pokemon` entry in `web/data/themes.json` and its rows here leaves a build made only of
original art and the published deck's own cards.
