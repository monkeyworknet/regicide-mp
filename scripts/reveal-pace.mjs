#!/usr/bin/env node
// 0.9.8, request 1: no bot acts while a reveal is on the screen.
//
// The table reveal is drawn by the browser for the other seats. Before 0.9.8 the bot
// loop ticked on a fixed 2.4 s clock, so a royal turn (play, defeat, entry = up to
// ~4.7 s of panels) had the next bot action land while the last one was still on
// screen. The fix is a server-side reveal budget, and this is its proof in the browser
// the players use: while `#table-reveal` is on screen the room sequence may not move —
// except for the advances this driver's own seat produced, which are attributed to it
// and never counted (a host tab shows no panel for its own play).
//
// The host seat is a real seat and the script plays it over the API, so the table is
// not waiting on a human. Two bot seats keep the reveals coming.
//
//   ./bin/regicide must exist. node scripts/reveal-pace.mjs
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import net from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { Browser, sleep } from './user-test/browse.mjs';

const ROOT = fileURLToPath(new URL('..', import.meta.url));
const RUNTIME_MS = 18000;
const SAMPLE_MS = 80;
// VIOLATION_MS is the age below which an advance behind an unchanged panel is counted.
// It is deliberately far under the shortest server budget (a royal: 1.26 s; a play:
// 1.56 s), because the age is measured with the wrong clock. The clock starts at the
// first sample that sees the panel element, and that sample lands at T0 + δ + ε, where T0
// is the server's apply time: δ is network and frame handling, ε is the render, and a
// starved tab also loses up to one sample interval before it looks at all. The sequence
// advance, meanwhile, is timed from T0 on the server. So the measured age understates
// the server's elapsed time by that delay, and the error runs one way in any load that
// matters: the deficit a starved tab adds is unbounded, while the only thing that can
// push the age up is one late sample on the advance, bounded by the sample interval.
// Under the gate's five lanes on six vCPUs δ + ε can be most of a second, so a large
// observed age proves nothing — a move that is legal at server-elapsed 1.9 s presented
// as a client age of 1147 ms, which is exactly how the 1200 ms threshold failed twice.
// Only a small age is definite evidence: at 600 ms the panel would have to have been
// rendered more than 660 ms late against a 1.26 s budget before a legal move could look
// like this. Measured under twelve busy processes on six vCPUs, a legitimately paced
// advance over a 1.26 s royal panel read 1163-1292 ms; 600 sits below that range and
// below half of the shortest budget. The guarantee itself is pinned by
// TestZeroPanelActionKeepsTheRevealGate and the reveal budget fixture; this lane is a
// witness, so a threshold it can defend beats a tighter one it cannot.
const VIOLATION_MS = 600;
// JUDGED_PER_PANEL_MIN is the vacuity floor: how many times the sampler must have judged one
// panel before `noMoveDuringReveal` means anything. A judgement is two consecutive samples —
// the same panel element up at both, the sequence read at both, the second inside the panel's
// first VIOLATION_MS — and an advance in that pair is a candidate. So a pair with no advance
// is the property checked and held, which is what a compliant table produces; counting only
// the advances counts only the bug, and the defect this closes reported ten advances with not
// one judged and passed. A judgement takes two samples of one element, so one is the
// arithmetic minimum; the floor is three because a stretched sampler loses the window from
// both ends — the first sample of a panel can land late in it and the last can land past it —
// and a lane that caught a panel once has not shown the table was held for any length of time.
// The panel clock starts at the sampler's own first sight of the element, so a slow render does
// not eat the window; only the sample interval does. At the 82 ms interval measured here a
// 1.26-1.56 s panel is judged seven times, over five gate runs, beside twelve busy processes
// and again beside twenty-four, so three is slack rather than a tune.
const JUDGED_PER_PANEL_MIN = 3;

const checks = [];
const check = (name, ok, detail) => {
  checks.push({ name, ok: Boolean(ok), detail: detail ?? null });
  console.log(JSON.stringify({ name, ok: Boolean(ok), detail: detail ?? null }));
};

function freePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.once('error', reject);
    srv.listen(0, '127.0.0.1', () => {
      const { port } = srv.address();
      srv.close(() => resolve(port));
    });
  });
}

async function waitHealth(base, ms) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    try {
      const res = await fetch(`${base}/api/health`);
      if (res.ok) return true;
    } catch {
      /* not listening yet */
    }
    await sleep(100);
  }
  return false;
}

const port = await freePort();
const base = `http://127.0.0.1:${port}`;
const data = mkdtempSync(join(tmpdir(), 'reveal-pace-'));
const profile = mkdtempSync(join(tmpdir(), 'reveal-pace-profile-'));
const server = spawn(join(ROOT, 'bin/regicide'), ['-addr', `127.0.0.1:${port}`, '-data', data], {
  stdio: ['ignore', 'ignore', 'pipe'],
});
server.stderr.on('data', () => {});
let browser = null;

const api = async (method, path, body, headers = {}) => {
  const res = await fetch(base + path, {
    method,
    headers: { 'Content-Type': 'application/json', ...headers },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  return { status: res.status, body: await res.json().catch(() => null) };
};

// hijackSeat gives the tab the host's chair via the client's own seat record, so the
// board is the host's board without a second join and without typing a code.
async function hijackSeat(code, token) {
  const tab = await browser.eval(`(() => {
    let id = sessionStorage.getItem('regicide.tab');
    if (!id) { id = 'reveal-pace'; sessionStorage.setItem('regicide.tab', id); }
    localStorage.setItem('regicide.room.${code}.' + id, JSON.stringify({ seat: 0, token: ${JSON.stringify(token)} }));
    return id;
  })()`);
  await browser.open(`${base}/?room=${code}`);
  return tab;
}

try {
  if (!(await waitHealth(base, 8000))) throw new Error('server did not answer /api/health');

  const created = await api('POST', '/api/rooms', { theme: 'simple' });
  if (created.status !== 201) throw new Error(`create room: ${created.status} ${JSON.stringify(created.body)}`);
  const code = created.body.code;
  const host = { 'X-Regicide-Seat': `0:${created.body.token}` };
  for (let i = 0; i < 2; i += 1) {
    const added = await api('POST', `/api/rooms/${code}/addbot`, {}, host);
    if (added.status !== 200) throw new Error(`addbot: ${added.status} ${JSON.stringify(added.body)}`);
  }
  const ready = await api('POST', `/api/rooms/${code}/ready`, { ready: true }, host);
  if (ready.status !== 200) throw new Error(`ready: ${ready.status} ${JSON.stringify(ready.body)}`);
  const lobby = await api('GET', `/api/rooms/${code}`, undefined, host);
  const started = await api('POST', `/api/rooms/${code}/start`, { expectedSeq: lobby.body.seq }, host);
  if (started.status !== 200) throw new Error(`start: ${started.status} ${JSON.stringify(started.body)}`);

  browser = await Browser.start({ profile, width: 1440, height: 900 });
  await browser.open(`${base}/`);
  await browser.waitFor('Boolean(window.__regicide)', 15000);
  await hijackSeat(code, created.body.token);
  await browser.waitFor("Boolean(document.querySelector('#seats .seat'))", 15000);

  // The host's own turn is played over the API: the reveal is for the other seats, so
  // the browser is the audience, not the actor. Play needs the current seq, so every
  // action reads the room first.
  //
  // hostProduced is the set of seq values this driver's own actions minted, and it is
  // what makes the sampler able to tell whose advance it saw. The host tab skips its own
  // play panel (app.js flushTableReveal drops a non-royal panel for the mover, and
  // coop.revealSkipsTheActor checks it), while the panels of the other seats are queued
  // behind whatever is playing, so a host move's seq advance routinely lands behind a
  // BOT's unchanged panel. Nothing about the panel or its age says that; only the driver
  // knows, and the POST answer carries it: applyForLocked bumps the session's sequence
  // by exactly one per accepted action and the response reports the post-mutation seq.
  // hostExpected keeps the pre-move seq each action was sent against, so every producer
  // can be checked to be one past a seq this driver actually held — that pairing is what
  // the attribution below stands on.
  //
  // The driver still waits out a visible reveal, as a person would: a host that spams
  // actions mid-panel queues rival reveals behind the panel and turns most advances into
  // the host's own, which costs the window the bot samples this lane exists to judge.
  const hostProduced = new Set();
  const hostExpected = new Set();
  let hostActs = 0;
  let driving = true;
  const drive = (async () => {
    while (driving) {
      const panel = await browser.eval("Boolean(document.querySelector('#table-reveal'))");
      if (panel) { await sleep(150); continue; }
      const room = await api('GET', `/api/rooms/${code}`, undefined, host);
      const legal = room.body && room.body.state && room.body.state.legal;
      if (room.status === 200 && Array.isArray(legal) && legal.length > 0) {
        const act = legal.find((a) => a.type === 'play' || a.type === 'pay_damage') || legal[0];
        const action = { type: act.type };
        if (act.cardIds) action.cardIds = act.cardIds;
        if (act.type === 'choose_next_seat') action.seat = 1;
        const expectedSeq = room.body.seq;
        const sent = await api('POST', `/api/rooms/${code}/actions`, {
          action,
          expectedSeq,
        }, host);
        if (sent.status === 200) {
          hostActs += 1;
          hostExpected.add(expectedSeq);
          if (sent.body && typeof sent.body.seq === 'number') hostProduced.add(sent.body.seq);
        }
      }
      await sleep(250);
    }
  })();

  const startedAt = Date.now();
  let prevPanel = false;
  let prevSeq = -1;
  let firstSeq = -1;
  let panels = 0;
  // judged counts the panel judgements described at JUDGED_PER_PANEL_MIN; judgedInPanel and
  // bestPanelJudged keep the same count for the panel on screen and for the best of the run.
  let judged = 0;
  let judgedInPanel = 0;
  let bestPanelJudged = 0;
  let prevT = 0;      // when the previous sample was taken, for the sampler's own gap
  let botAdvances = 0;
  let lastNews = 0;   // last sample where the table moved or a panel was up
  let maxQuiet = 0;   // longest stretch with neither, i.e. a stalled table
  // candidates holds every advance that landed behind an unchanged panel under the age
  // threshold. They are classified after the drive loop has stopped, not here: the tab
  // can apply the host's own move before the POST answer that names it reaches this
  // process, so a decision taken at sample time would blame the host for its own move.
  const candidates = [];
  while (Date.now() - startedAt < RUNTIME_MS) {
    // `same` is the panel the previous sample saw, still on screen. A new overlay is a
    // new element, so a queue handover (the table moved and the next reveal started on
    // the same frame) is not a candidate. A move behind a panel that did not change is:
    // either a bot acting while the player is still reading the last action, or the host
    // seat's own move, whose panel this tab never shows. The sample cannot tell them
    // apart — only the driver's record of the seqs it produced can, which is why the age
    // is screened here and the attribution happens after the drive loop stops.
    const snap = await browser.eval(`(() => {
      const el = document.querySelector('#table-reveal');
      const same = Boolean(el) && el === window.__revealPaceEl;
      if (el && !same) window.__revealPaceStart = performance.now();
      window.__revealPaceEl = el;
      return { seq: window.__regicide.roomSeq(), panel: Boolean(el), same,
        age: el ? Math.round(performance.now() - window.__revealPaceStart) : 0,
        label: el ? el.textContent.trim().slice(0, 48) : '' };
    })()`);
    const t = Date.now() - startedAt;
    const sincePrev = t - prevT;
    if (snap.panel && !prevPanel) panels += 1;
    // A reveal panel is a new element every time: nextTableReveal builds the overlay and the
    // queue removes it before the next panel is built. So a panel on screen whose element is
    // not the previous sample's is a different panel, even when the queue handed over without
    // a frame between them, and its count starts over.
    if (snap.panel && !snap.same) judgedInPanel = 0;
    // The property is about the part of the reveal the player is guaranteed to read: an
    // advance in the first VIOLATION_MS of a panel is a bot acting on a reveal the
    // player has not finished. A panel older than that may still be on screen because
    // this tab's clock started late under the gate's five lanes — see VIOLATION_MS.
    // The detail carries the sampler's own health as well as the age, because the next
    // report has to say whether the lane was starved rather than the gate broken: the
    // sample interval, and the wall time that actually elapsed before this sample ran.
    // prevSeq < 0 is the first sample that ever saw a sequence: its jump has nothing to
    // be a step from.
    if (snap.same && typeof snap.seq === 'number' && prevSeq >= 0
        && snap.seq > prevSeq && snap.age < VIOLATION_MS) {
      candidates.push({ from: prevSeq, to: snap.seq, age: snap.age, label: snap.label, t, gap: sincePrev });
    }
    if (typeof snap.seq === 'number' && firstSeq < 0) firstSeq = snap.seq;
    // One judgement: the same panel was on screen at this sample and the one before it, the
    // sequence was read at both, and the panel is still young enough for an advance to count.
    // The candidate test above is the same pair, so a judgement that produced no candidate is
    // the property held rather than the property untested. This is the lane's denominator.
    if (snap.same && typeof snap.seq === 'number' && snap.age < VIOLATION_MS) {
      judged += 1;
      judgedInPanel += 1;
      if (judgedInPanel > bestPanelJudged) bestPanelJudged = judgedInPanel;
    }
    const moved = typeof snap.seq === 'number' && snap.seq > prevSeq;
    if (snap.panel || moved) {
      lastNews = t;
      if (moved && !snap.panel) botAdvances += 1;
    } else if (t - lastNews > maxQuiet) {
      maxQuiet = t - lastNews;
    }
    if (process.env.REVEAL_PACE_TRACE) {
      console.error(JSON.stringify({ t, gap: sincePrev, seq: snap.seq, panel: snap.panel, same: snap.same, age: snap.age, label: snap.label }));
    }
    prevT = t;
    prevPanel = snap.panel;
    if (typeof snap.seq === 'number') prevSeq = snap.seq;
    await sleep(SAMPLE_MS);
  }
  const seqDelta = prevSeq - firstSeq;
  driving = false;
  await drive;

  // Classify the candidates now that every host answer is recorded. Three outcomes, and
  // each is a statement about who moved rather than about how old the panel looked.
  let violations = 0;
  let hostAdvances = 0;
  let bursts = 0;
  let worst = '';
  for (const c of candidates) {
    // A jump of more than one seq between two samples is a frame burst: several applies
    // landed between this sample and the last, so the sample cannot say which movement
    // the panel belongs to — the tab was starved, not necessarily the table rushed. A
    // burst is neither a violation (blaming the tab's starvation for the table's
    // behaviour) nor clean (it may have hidden one), so it is counted on its own and
    // reported. Tested first, so an unattributable jump can never be excused by whose
    // seq it happens to end on.
    if (c.to - c.from > 1) {
      bursts += 1;
      continue;
    }
    // A single step onto a seq this driver produced is the host's own move: the host tab
    // shows no panel for it, so the bot's panel behind it is the same element with the
    // same age, and no panel evidence can separate the two. It never counts.
    if (hostProduced.has(c.to)) {
      hostAdvances += 1;
      continue;
    }
    violations += 1;
    worst = `${c.label} at ${c.t}ms (panel age ${c.age}ms < ${VIOLATION_MS}ms, sample interval ${SAMPLE_MS}ms, ${c.gap}ms since the previous sample): seq ${c.from} -> ${c.to}, not a host-produced seq`;
  }
  // The server fact the attribution stands on: an accepted action bumps the room
  // sequence by exactly one, so a produced seq is one past the seq the driver sent
  // against. If that ever stops holding, hostProduced no longer names single movements
  // and the lane must say so instead of exempting an advance on a coincidence.
  const unpaired = [...hostProduced].filter((seq) => !hostExpected.has(seq - 1));

  // At least two panels, not three: under five parallel gate lanes a 18 s window can
  // hold only a few bot actions, and the property under test is the overlap, not a
  // quota of reveals.
  check('revealPace.panelsSeen', panels >= 2, `${panels} panels`);
  check('revealPace.botsMoved', botAdvances >= 2, `${botAdvances} advances after a reveal`);
  // One host action is enough: the host path is proven the moment a single
  // host-driven seq advance appears beside the bots'. Under the gate's five parallel
  // lanes the driver's room GETs can be slow enough that only one lands in the window.
  check('revealPace.hostPlayed', hostActs >= 1, `${hostActs} host actions`);
  check('revealPace.noMoveDuringReveal', violations === 0, worst || `${violations} violations`);
  // The other half of the property: the gate must not stop the table. The sequence has
  // to advance several times in the run, and there must be no long stretch with neither
  // a panel nor a move. The pace is 2.4 s, but the gate runs this lane beside four
  // others, so a slow tick is normal; 8 s still catches a gate that never releases
  // (that would be the whole 16 s run).
  check('revealPace.tableKeepsMoving', seqDelta >= 4, `seq ${firstSeq} -> ${prevSeq}`);
  check('revealPace.noStall', maxQuiet <= 8000, `longest quiet stretch ${maxQuiet}ms`);
  // The vacuity guard, and it is not a quota of reveals: it says whether `noMoveDuringReveal`
  // had an input. A compliant table produces no advance behind an on-screen panel, so the
  // ledger reads "of 0 advances held at a panel" on every clean run — and a run that judged
  // nothing reads exactly the same, which is how two green runs passed while exercising
  // nothing (FLAKES 13). The judgement count is what separates them, and with none the lane
  // must fail and say it did not exercise the property rather than report a pass.
  //
  // Why the floor is not on the ledger: a ledger entry needs an advance inside a panel that
  // was already on screen at the previous sample. A bot's advance cannot be one —
  // flushTableReveal builds the panel in the same adopt that moved the sequence, so the
  // sampler's first sight of that advance always comes with a new element (`same` false) and
  // it is counted as a move after a reveal instead. Only a violation, or the host's own
  // panel-less move landing behind a bot panel, ever reaches the ledger, and the driver waits
  // out visible panels, so the second is rare by design. A floor there would fail every clean
  // run instead of a vacuous one.
  //
  // Reported last but one because the gate row prints the tail of the run's details: the PASS
  // has to carry the evidence it stands on, not only the ledger's zero.
  check('revealPace.panelJudged', bestPanelJudged >= JUDGED_PER_PANEL_MIN,
    bestPanelJudged >= JUDGED_PER_PANEL_MIN
      ? `best panel judged ${bestPanelJudged}x inside its ${VIOLATION_MS}ms window, ${judged} across ${panels} panels, `
        + `${candidates.length} advances held at a panel, ${violations} violations`
      : `no advance was held at a panel while it was on screen, so the pacing property was not exercised: `
        + `the best of ${panels} panels was judged ${bestPanelJudged}x inside its ${VIOLATION_MS}ms window `
        + `(${JUDGED_PER_PANEL_MIN} needed), ${judged}x in all; `
        + `${candidates.length} advances held at a panel, ${hostAdvances} host-produced, ${bursts} bursts, `
        + `${violations} violations`);
  // The attribution's ledger, and the only reason the violation count means anything:
  // every advance held at an unchanged panel is classified exactly once, and every host
  // seq it exempts is one past a seq this driver actually sent an action against.
  check('revealPace.advancesAttributed',
    candidates.length === violations + hostAdvances + bursts && unpaired.length === 0,
    `seq ${firstSeq} -> ${prevSeq}: of ${candidates.length} advances held at a panel, `
      + `${hostAdvances} host-produced, ${bursts} bursts, ${violations} violations`
      + (unpaired.length === 0 ? '' : `; ${unpaired.length} host seqs not one past their expectedSeq`));
} catch (err) {
  check('revealPace.exception', false, String(err && err.stack ? err.stack : err).slice(0, 400));
} finally {
  if (browser) await browser.close().catch(() => {});
  server.kill('SIGTERM');
  rmSync(data, { recursive: true, force: true });
  rmSync(profile, { recursive: true, force: true });
}

const pass = checks.length > 0 && checks.every((c) => c.ok);
console.log(JSON.stringify({ pass }));
process.exit(pass ? 0 : 1);
