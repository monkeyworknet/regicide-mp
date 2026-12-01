# User-test playbook

The browser campaign for `docs/PLAYTEST-3-PLAN.md` §7. Four fresh-context agents play
their own bot games, then one shared four-human table, then one solo deep pass. The
checklists live in `checks.json`; this file is how to run them again.

## One-time

- `chromium` on PATH; Node 24 (global `WebSocket`, `fetch`).
- Nothing else. No npm install, no test framework.

## Run

```bash
cd ~/projects/regicide-mp/p3-playtest-fixes
./scripts/gate.sh                              # never user-test a red build
./scripts/user-test/serve.sh start             # :8399, /tmp/p3-user-data
RUN=artifacts/p3-usertest/$(date +%Y%m%d-%H%M)
node scripts/user-test/prepare.mjs --phase A --run "$RUN"
# one workflow call from the parent session:
#   subagent({ workflow: "scripts/user-test/campaign.workflow.js",
#              args: { phase: "A", run: "<abs run>", repo: "<abs repo>" },
#              options: { timeoutMs: 2100000 } })
node scripts/user-test/report-check.mjs "$RUN/phaseA"
```

If phase A has failures, fix them and rerun **only** phase A (`prepare.mjs --phase A`
with a new subdirectory such as `.../A-rerun`). Then:

```bash
node scripts/user-test/prepare.mjs --phase B --run "$RUN"
# workflow args { phase: "B", ... }
node scripts/user-test/report-check.mjs "$RUN/phaseB"

node scripts/user-test/prepare.mjs --phase C --run "$RUN"
# workflow args { phase: "C", ... }
node scripts/user-test/report-check.mjs "$RUN/phaseC"

./scripts/user-test/serve.sh stop
```

Then append a row to `docs/USER-TEST-LOG.md` and triage P0/P1/P2.

## What each agent gets

`prepare.mjs` writes, for every agent:

```
<run>/phase<X>/<agent>/
  PROMPT.md    cold-start brief (role, rules, protocol, report shape)
  CHECKS.md    the checklist: ID, expected, visual?, verdict, evidence
  profile/     its own Chromium profile (localStorage = its seat)
  shots/       screenshots
```

The workflow only passes the paths, so prompts never hit the args size limit.

## Phase A (4 independent bot games)

| Agent | Deck | Seats | Viewport | Options |
|---|---|---|---|---|
| agent1 | official | 1 + 2 bots | 1440x900 | defaults, Bot fill ON |
| agent2 | simple | 1 + 1 bot | 390x844 | defaults, Bot fill ON |
| agent3 | 8bit | 1 + 3 bots | 1920x1080 | pass-on-defeat ON, Bot fill OFF |
| agent4 | official | 1 + 2 bots | 2560x1600 | defaults, Bot fill ON |

All four run in parallel. Each follows A1–A17 in `checks.json`: menu, host, bots, deal,
stats row, hand centring, a legal play, bot pacing, history, rules, settings,
credits, zoom, menu, end sheet, layout, console, leave.

## Phase B (4 humans, one table)

No parent-side room creation. The four agents elect a host by creating
`<run>/phaseB/room.json` with `wx` (first writer wins). The host creates the room in
the UI, writes the code, and waits for three `joined-agentN.json` markers before
dealing. The checks are B1–B15: lobby roles, one human round, crown handover,
disconnect → bot → reclaim, watch mode, leave/renumber, the retired dot check (B11, D-85), history
attribution, reconnect chip, close table.

Roles are assigned by agent id, with fallbacks if the host or a role player is the one
disconnecting: agent4 disconnects/reclaims, agent3 opens the watch profile, agent2
leaves, the elected host closes the table.

## Phase C (solo deep pass)

One agent, C1–C10: all five decks, fixed vs random seed, leaderboard eligibility,
every rule toggle in its own run, card back/Joker overrides, every interaction and
menu, restart/abandon, 390 and 1440 layouts, console/network clean.

## Pass/fail

`report-check.mjs` is mechanical: every ID once, a verdict, a real screenshot for a
visual PASS, no missing agent report. It prints console and HTTP >= 400 warnings; the
parent decides whether an expected 4xx was part of a negative test.

Global rules (from the plan):

- Any uncaught exception or unexpected 4xx/5xx fails the campaign.
- A check silently skipped, a PASS contradicted by its screenshot, a stale seat after
  leaving, a hand visible to another seat, or a double-accepted action fails it.
- P2-only findings are listed for the operator; P0/P1 are fixed and the affected phase
  is rerun.

## The checks a shared table cannot self-verify

Two scripts close the gaps the campaign found, and run in the merge gate:

```bash
node scripts/coop-disconnect.mjs   # B7/B8/B16: bot fill, reclaim, end sheet (~2.5 min)
node scripts/stream-drop.mjs       # B13: paused TCP link, chip at 12s, one action (~40 s)
```

Both start their own server on a free port with a temp data dir and two real Chromium
profiles; neither touches `artifacts/`.

## Traps

- **One server.** `serve.sh start` refuses a busy port and keeps a pid file; agents may
  never start/stop/rebuild. A second server means half the seats are in another room.
- **Profiles are state.** A reconnect test needs the same `profile/` directory. Do not
  delete it mid-phase.
- **`pkill -f` kills the invoking shell.** Use PIDs; `browse.mjs` kills only its group.
- **60s bot fill, 90s away.** A disconnect check must wait ~75s, not 10.
- **Co-op sets** are official, simple and 8bit; there is no Pokémon table.
- **`web/` is embedded.** Rebuild before a campaign; `serve.sh start` does it.
- Screenshots are gitignored under `artifacts/`. Only the log and the kit are committed.
- `serve.sh start` archives `<data>/replays/*.jsonl` to `../corpus/<timestamp>/` before it
  wipes the disposable data dir. Keep that directory outside the worktree: pruning the
  worktree deletes `artifacts/`.
- The parent verifies `git status --short` after a campaign: an agent that edited source
  is a failed campaign even if every check passed.
