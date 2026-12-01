#!/usr/bin/env node
// Prepare one phase of the user-test campaign: run tree, per-agent PROMPT.md and
// CHECKS.md, and metadata.json. The prompts are the cold-start briefs the workflow
// children read; nothing here drives a browser.
//
//   node scripts/user-test/prepare.mjs --phase A --run artifacts/p3-usertest/20261118-1010
//   node scripts/user-test/prepare.mjs --phase B --run <same> --base http://127.0.0.1:8399
//
// Exit 0 prepared, 1 bad arguments, 2 could not read the checklist or health.
import { execSync } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const REPO = resolve(HERE, '../..');
const CHECKS = JSON.parse(readFileSync(join(HERE, 'checks.json'), 'utf8'));
const BRIEF = readFileSync(join(HERE, 'briefs/agent-brief.md'), 'utf8');

const argv = process.argv.slice(2);
const arg = (name, dflt) => {
  const i = argv.indexOf(`--${name}`);
  return i >= 0 && argv[i + 1] ? argv[i + 1] : dflt;
};
const phase = (arg('phase', '')).toUpperCase();
const run = resolve(arg('run', `artifacts/p3-usertest/${new Date().toISOString().slice(0, 16).replace(/[-:T]/g, '')}`));
const base = arg('base', 'http://127.0.0.1:8399').replace(/\/$/, '');
const model = arg('model', CHECKS.model);

if (!['A', 'B', 'C'].includes(phase)) {
  console.error('prepare: --phase A|B|C is required');
  process.exit(1);
}

const phaseKey = `phase${phase}`;
const phaseDir = join(run, phaseKey);
const phaseDef = CHECKS[phaseKey];
const isA = phase === 'A';
const requested = arg('agents', '');
const allAgents = isA ? phaseDef.assignments.map((a) => a.id) : Array.from({ length: phaseDef.agents }, (_, i) => `agent${i + 1}`);
const agents = requested
  ? requested.split(',').map((s) => s.trim()).filter((id) => allAgents.includes(id))
  : allAgents;
if (agents.length === 0) {
  console.error(`prepare: --agents must name some of ${allAgents.join(',')}`);
  process.exit(1);
}
if (phase === 'B' && requested) console.error('prepare: --agents is ignored for a shared table; all four seats are needed');

function health() {
  try {
    return execSync(`curl -fsS --max-time 3 ${base}/api/health`, { encoding: 'utf8' });
  } catch {
    return '';
  }
}

const healthText = health();
let version = 'unknown';
try { version = JSON.parse(healthText).version || 'unknown'; } catch { /* server may be down */ }
let gitRev = 'unknown';
try { gitRev = execSync('git rev-parse --short HEAD', { cwd: REPO, encoding: 'utf8' }).trim(); } catch { /* not a repo */ }

const PROTOCOLS = {
  A: `You are alone at your own table. Follow CHECKS.md in order.

- Pick the assigned deck on the menu, then **Host MP**. The lobby gives you a code.
- Add exactly the assigned number of bots with **Add a bot**. Set the assigned options
  (the rules switch and Bot fill are host-only lobby controls).
- Deal and play. When the bar says "Select cards to pay N", click cards in your hand
  until the damage is covered, then press the Discard/Done paying button. A turn that
  is never paid never ends, so the bots never act.
- Record the wall-clock gap between two consecutive bot actions with a
  \`MutationObserver\` on \`#history-list\` or by polling the last-play bubble; the check
  needs the number, not an impression. A bot turn with only one action still needs its
  bubble captured; then play another turn and look for a second action.
- Open the played-pile sheet right after a play, before payment or a defeat clears it.
- Take each screenshot before moving on. Use \`b.shot(dir + '/shots/aNN-name.png')\`.
- If the run ends early, that is fine: the remaining checks are about the UI, not the
  score. Leave the table cleanly at the end.`,
  B: `All four agents are launched at once. Share one table through files in
\`${run}/phaseB\`. Do not use the API to create or join the room; use the UI.

Host election (first step, before anything else):
1. \`mkdir -p ${run}/phaseB\`
2. Try \`openSync('${run}/phaseB/room.json', 'wx')\`. If it succeeds, **you are the host**:
   write \`{"code":"","host":"<you>"}\`, then create the room through the UI
   (deck **official**, **Bot fill ON**, no bots), update the file with the real code,
   and write \`${run}/phaseB/joined-<you>.json\` with your seat (normally 0). The host
   is a joiner too; without its own marker the barrier waits for a file nobody writes.
3. If the file already exists, poll it every 2s (max 5 min) until it has a code, then
   join through the UI (**Join MP** + **Room code**), and write
   \`${run}/phaseB/joined-<you>.json\` with your seat number.
4. The host waits until \`joined-agent*.json\` exists for all four agents (max 10 min),
   checks the lobby shows 4 human seats, then starts the game.

Then, in this order, with the whole table observing:

- Play one full round. Each agent plays on its own turn. Waiting seats may select but
  not play (B4).
- **Crown handover**: the host opens Menu -> The table -> hands the crown to the
  lowest-numbered present non-host seat. That seat confirms it has The table controls
  and hands the crown back. Both take a screenshot (B6).
- **Disconnect**: agent4 closes its browser and writes
  \`${run}/phaseB/offline-agent4.json\`, then waits. The others poll the rail: within
  ~75s the seat must read \`bot\` and the bot must act (B7). Agent4 then restarts the
  browser on the same profile, opens \`${base}/?room=<code>\`, and confirms the seat is
  human again with its own hand (B8). If agent4 was the host, agent1 takes this role
  and the host hands the crown away first.
- **Watch**: agent3 (or the next agent that is not host and not disconnected) opens a
  second profile at \`${base}/?room=<code>&watch=1\` and checks B9. Close that extra
  browser afterwards.
- **Dots (retired)**: there is no pointer relay or dot layer since 0.9.5 (D-85). For B11,
  confirm no #dots/#felt markup exists and a pointer move posts nothing to /cursor.
- **Leave**: agent2 (or the next non-host) leaves through Menu -> Leave the table.
  The rest confirm the seat is marked left/bot and the remaining seats continue without
  a reload (a dealt table does not renumber; only a lobby seat does) and the leaving tab
  lands on a clean menu with no lobby underneath (B10).
- **Close**: the host closes the table; every guest returns to the menu (not a dead
  lobby), the open-tables list drops the room, and no stale board or seats remain (B14).

If the game is still live near the time limit, force the end-of-game flow (B16): every
seat presses Done paying without covering the attack, which is a legal loss. Then check
the result sheet, Copy log, the host's Download the log and Watch the replay, the guest
view (no Play again), and Back to the table. The host may then close the table.

Every step writes a small marker file \`${run}/phaseB/mark-<step>-<you>.json\` so the
other three can see it happened. Time limits are real: if a rendezvous times out,
record FAIL with what you saw and move on.`,
  C: `Solo deep pass. Follow CHECKS.md in order, at 390x844 first and then 1440x900.

- Use **Set seed** for the fixed-seed run (C2) and a separate random-seed run (C3).
  During play the seed must not appear on the board or in History; it is on the end
  sheet because you chose it.
- The Settings rules apply to the **next** run, so each rule toggle needs its own run.
- exactDamage (C4) is only proven by an exact kill. Select cards and read the number on
  the Play button; attack only when it equals the royal's remaining health. If this
  turn offers no exact total, do not attack: pay or yield and look again next turn.
  After the kill, History must read "defeated <royal> — exact" and a \`recruit\` line,
  and the tavern must show that royal on top.
- Open every menu in C7 at least once and close it the way a player would.
- Screenshot the board at both widths for C9.
- To reach the end-of-game sheet quickly, play one card and then press Done paying
  without covering the attack: that is a legal loss. On the sheet, do C11 in this order:
  History, Copy log, Download the log, Watch the replay, **New run** (a fresh deal from
  the sheet), then play another short loss and **Main menu** (back to the menu, saved
  session cleared). The replay viewer opens in a new tab; capture the URL by overriding
  \`window.open\`, then open it with the same browser. Check the step buttons and the seat
  switch (C12).
- Expected 4xx, not failures: \`403 /api/leaderboard\` for a chosen seed (C2/C11) and
  \`404 /api/sessions/<id>\` when the tab resumes a session the server no longer has
  (the client clears it and shows the menu). Any other 4xx/5xx is a failure; name the
  URL and why.`,
};

const protocol = PROTOCOLS[phase];
mkdirSync(phaseDir, { recursive: true });
if (phase === 'B') {
  const roomFile = join(phaseDir, 'room.json');
  if (existsSync(roomFile)) rmSync(roomFile);
  for (const f of ['joined-agent1.json', 'joined-agent2.json', 'joined-agent3.json', 'joined-agent4.json', 'offline-agent4.json']) {
    rmSync(join(phaseDir, f), { force: true });
  }
}

const assignmentFor = (id) => {
  if (!isA) return phase === 'B' ? 'Four humans, one shared table. Follow the Protocol section exactly.' : 'One solo run, all five card sets, every menu.';
  const a = phaseDef.assignments.find((x) => x.id === id);
  return `Deck **${a.deck}**, ${a.humans} human + ${a.bots} bot(s), viewport **${a.viewport}**, ${a.options}. Extra focus: ${a.focus}.`;
};

const viewportFor = (id) => {
  const a = isA ? phaseDef.assignments.find((x) => x.id === id) : null;
  const vp = a ? a.viewport : '1440x900';
  const [w, h] = vp.split('x').map(Number);
  return { w, h, label: vp };
};

const tableHeader = '| ID | Expected | Visual | Verdict | Evidence |\n|---|---|---|---|---|\n';
for (const id of agents) {
  const dir = join(phaseDir, id);
  mkdirSync(join(dir, 'shots'), { recursive: true });
  mkdirSync(join(dir, 'profile'), { recursive: true });
  const vp = viewportFor(id);
  const prompt = BRIEF
    .replaceAll('{{AGENT}}', id)
    .replaceAll('{{PHASE}}', phase)
    .replaceAll('{{REPO}}', REPO)
    .replaceAll('{{BASE}}', base)
    .replaceAll('{{AGENT_DIR}}', dir)
    .replaceAll('{{CHECKS_PATH}}', join(dir, 'CHECKS.md'))
    .replaceAll('{{TIMEOUT}}', phase === 'B' ? '35' : '25')
    .replaceAll('{{ASSIGNMENT}}', assignmentFor(id))
    .replaceAll('{{PROTOCOL}}', protocol)
    .replaceAll('{{VP_W}}', String(vp.w))
    .replaceAll('{{VP_H}}', String(vp.h));
  writeFileSync(join(dir, 'PROMPT.md'), prompt);
  const rows = phaseDef.checks.map((c) => `| ${c.id} | ${c.expected.replaceAll('|', '\\|')} | ${c.visual ? 'yes' : 'no'} | | |`).join('\n');
  writeFileSync(join(dir, 'CHECKS.md'), `# Checks — ${phase} / ${id}\n\nViewport: ${vp.label}\n\n${tableHeader}${rows}\n`);
}

const metadata = {
  run,
  phase,
  preparedAt: new Date().toISOString(),
  model,
  base,
  repo: REPO,
  gitRev,
  version,
  health: healthText ? 'ok' : 'unreachable',
  agents: agents.map((id) => ({ id, ...viewportFor(id), assignment: assignmentFor(id) })),
};
writeFileSync(join(phaseDir, 'metadata.json'), JSON.stringify(metadata, null, 2) + '\n');

console.log(`prepared phase ${phase} in ${phaseDir}`);
console.log(`  agents: ${agents.join(', ')}`);
console.log(`  build:  ${version} (${gitRev})  server: ${base} (${metadata.health})`);
console.log('  next:   subagent({ workflow: "scripts/user-test/campaign.workflow.js",');
console.log(`             args: { phase: "${phase}", run: "${run}", repo: "${REPO}" } })`);
if (metadata.health !== 'ok') {
  console.error('  WARNING: /api/health did not answer; start the test server first (serve.sh start)');
  process.exit(2);
}
