#!/usr/bin/env node
// A5.2 focus screenshots, plus the two royal-immunity pictures B11 shipped without.
//
// Why this exists: A5.2's proof is a picture of focus being drawn, and B11's
// outstanding item was "screenshots at 390 and 1440, both states of the royal's
// immunity mark". Both need a real board driven by real input, so this reuses the
// coop-shots.mjs approach exactly — its own server, its own Chromium over CDP, the
// host's seat in localStorage — and adds two things that lane never needed:
//
//   - focus reached by KEYBOARD (Input.dispatchKeyEvent, Tab), not element.focus(),
//     because :focus-visible keys on the input modality and a script focus proves
//     nothing. Each focused control's computed outline is asserted before the shot,
//     so the picture is of a ring the browser says it drew.
//   - a live 4-seat room seeded so the host's opening hand holds a Jester. A 2-seat
//     table cannot show the broken mark at all (JestersInTavern(2) is 0), and a 3-4
//     seat table reaches it by the only real path there is: the host plays the Jester
//     through the same buttons a player uses, and the royal's mark stays on the board,
//     struck through. No DOM state is staged; every state below came from the server.
//
//   node scripts/focus-shots.mjs                 # own server, temp data dir
//   BASE=http://127.0.0.1:8321 node scripts/focus-shots.mjs
//
// Exit: 0 pass, 1 an assertion failed, 2 could not run.
import { spawn } from 'node:child_process';
import net from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = join(HERE, '..');
const SHOTS = join(ROOT, 'docs/screens'); // the tracked dir; these are owed evidence

// focus-2 was found with the engine's own seeded deal (4 seats, official deck):
// the host's opening hand is AD J2 10S J1 2S against the JD, so the Jester is in
// hand on turn 1 and no draw luck is involved in reaching the broken mark.
const SEED = 'focus-2';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

class Page {
  constructor(ws) {
    this.ws = ws;
    this.id = 0;
    this.pending = new Map();
  }
  static async attach(target) {
    const ws = new WebSocket(target.webSocketDebuggerUrl);
    const page = new Page(ws);
    ws.addEventListener('message', (ev) => {
      const m = JSON.parse(ev.data);
      const slot = m.id && page.pending.get(m.id);
      if (!slot) return;
      page.pending.delete(m.id);
      if (m.error) slot.reject(new Error(JSON.stringify(m.error)));
      else slot.resolve(m.result);
    });
    await new Promise((res, rej) => {
      ws.addEventListener('open', res, { once: true });
      ws.addEventListener('error', rej, { once: true });
    });
    await page.send('Runtime.enable');
    await page.send('Page.enable');
    return page;
  }
  send(method, params = {}) {
    const id = ++this.id;
    this.ws.send(JSON.stringify({ id, method, params }));
    return new Promise((resolve, reject) => this.pending.set(id, { resolve, reject }));
  }
  async eval(expression) {
    const r = await this.send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || 'evaluate failed');
    return r.result.value;
  }
  async goto(url) {
    await this.send('Page.navigate', { url });
    for (let i = 0; i < 100; i++) {
      await sleep(100);
      const ready = await this.eval('document.readyState').catch(() => '');
      if (ready === 'complete') return;
    }
  }
  async viewport(width, height) {
    await this.send('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: width < 600 });
  }
  // A real Tab press, the way a player's keyboard does it. element.focus() would
  // move the caret but :focus-visible would not match, and the shot would prove
  // nothing about the ring.
  async tab() {
    await this.send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Tab', code: 'Tab', windowsVirtualKeyCode: 9, nativeVirtualKeyCode: 9 });
    await this.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Tab', code: 'Tab', windowsVirtualKeyCode: 9, nativeVirtualKeyCode: 9 });
  }
  async shot(path) {
    const r = await this.send('Page.captureScreenshot', { format: 'png' });
    const { writeFileSync } = await import('node:fs');
    writeFileSync(path, Buffer.from(r.data, 'base64'));
  }
  async activeMatches(sel) {
    return this.eval(`Boolean(document.activeElement && document.activeElement.matches(${JSON.stringify(sel)}))`);
  }
  // Tab until focus lands on the first element matching sel, then read the ring the
  // browser says it drew for it.
  async tabTo(sel, maxTabs = 60) {
    for (let i = 0; i < maxTabs; i++) {
      if (await this.activeMatches(sel)) break;
      await this.tab();
      await sleep(40);
    }
    if (!(await this.activeMatches(sel))) throw new Error(`Tab never reached ${sel}`);
    return this.eval(`(() => {
      const a = document.activeElement;
      const c = getComputedStyle(a);
      return { sel: ${JSON.stringify(sel)}, style: c.outlineStyle, width: c.outlineWidth, colour: c.outlineColor };
    })()`);
  }
}

// freePort asks the kernel for an unused port: the gate runs its browser lanes in
// parallel, so a guessed range is a collision waiting to happen.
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

async function startServer() {
  const port = await freePort();
  const data = mkdtempSync(join(tmpdir(), 'focus-shot-'));
  const proc = spawn(join(ROOT, 'bin/regicide'), ['-addr', `127.0.0.1:${port}`, '-data', data], {
    cwd: ROOT, stdio: 'ignore', detached: true,
  });
  return { proc, data, base: `http://127.0.0.1:${port}` };
}

async function waitForHealth(base, tries = 100) {
  for (let i = 0; i < tries; i++) {
    try {
      const r = await fetch(base + '/api/health');
      if (r.ok) return true;
    } catch { /* not up yet */ }
    await sleep(100);
  }
  return false;
}

async function launchChromium(userDir) {
  const proc = spawn('chromium', [
    '--headless=new', '--no-sandbox', '--disable-gpu', '--hide-scrollbars',
    '--remote-debugging-port=0', `--user-data-dir=${userDir}`, 'about:blank',
  ], { stdio: ['ignore', 'ignore', 'pipe'], detached: true });
  const portFile = join(userDir, 'DevToolsActivePort');
  for (let i = 0; i < 200; i++) {
    await sleep(100);
    try {
      const txt = (await import('node:fs')).readFileSync(portFile, 'utf8').split('\n');
      if (txt[0] && txt[1]) return { proc, port: Number(txt[0]) };
    } catch { /* not yet */ }
  }
  throw new Error('chromium did not open a devtools port');
}

async function api(base, method, path, body, seat) {
  const headers = { 'Content-Type': 'application/json' };
  if (seat) headers['X-Regicide-Seat'] = `${seat.seat}:${seat.token}`;
  const r = await fetch(base + path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await r.text();
  const json = text ? JSON.parse(text) : {};
  if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${text}`);
  return json;
}

// A four-seat room: the host plus three bots. Two-seat tables have no Jesters in
// the tavern at all (JestersInTavern(2) === 0), so the broken-immunity mark is a
// state only a 3-4 seat table can reach. The bots are the other chairs; the host
// acts first, and the Jester is played before any of them moves.
async function seatTable(base) {
  const room = await api(base, 'POST', '/api/rooms', { theme: 'official', seed: SEED });
  const host = { seat: room.seat, token: room.token };
  for (let i = 0; i < 3; i++) await api(base, 'POST', `/api/rooms/${room.code}/addbot`, undefined, host);
  return {
    code: room.code,
    host,
    // addbot bumps the table's sequence, and the host's open tab has seen the last
    // one: the deal reads the seq the screen shows rather than counting bumps, so a
    // subscription that moved the sequence cannot turn this into a 409.
    deal: async () => {
      const view = await api(base, 'GET', `/api/rooms/${room.code}`, undefined, host);
      return api(base, 'POST', `/api/rooms/${room.code}/start`, { expectedSeq: view.seq }, host);
    },
  };
}

async function removeWithRetry(dir, tries = 10) {
  for (let i = 0; i < tries; i++) {
    try {
      rmSync(dir, { recursive: true, force: true });
      return;
    } catch {
      await sleep(150);
    }
  }
}

const waitFor = (page, expression, tries = 100) => new Promise((resolve, reject) => {
  const tick = async (i) => {
    const ok = await page.eval(expression).catch(() => false);
    if (ok) return resolve(true);
    if (i >= tries) return reject(new Error(`timed out waiting for: ${expression}`));
    setTimeout(() => tick(i + 1), 100);
  };
  tick(0);
});

// Open the host's tab, seat and all, exactly the way a returning player's tab has it.
// A room that has not dealt shows the LOBBY with #board hidden, so this waits for the
// room screen — lobby or board — and never for the board alone.
async function openHostRoom(page, base, table) {
  await page.goto(base + '/');
  await page.eval(`localStorage.setItem('regicide.room.${table.code}', ${JSON.stringify(JSON.stringify(table.host))})`);
  await page.goto(`${base}/?room=${table.code}`);
  await waitFor(page, "Boolean(document.querySelector('#lobby') && !document.querySelector('#lobby').hidden)"
    + " || Boolean(document.querySelector('#board') && !document.querySelector('#board').hidden)");
}

// The dealt board: the royal and the host's hand are drawn.
async function waitForDealtBoard(page) {
  await waitFor(page, "document.querySelectorAll('#hand .card').length > 0 && Boolean(document.querySelector('#enemy-card .card'))");
}

// The hand card focused by keyboard: the LAST card is selected first (a click, the
// way a player arms the Play button), so the card the Tab walk lands on — the first
// in DOM order — is an unselected card and the ring is the only thing on it.
async function focusShots(page, width, name, problems) {
  await page.viewport(width, width < 600 ? 844 : 900);
  await sleep(400);
  await page.eval("(() => { const cards = document.querySelectorAll('#hand .card'); cards[cards.length - 1].click(); return true; })()");
  await sleep(300);
  const handRing = await page.tabTo('#hand .card');
  await page.shot(join(SHOTS, `focus-hand-${name}.png`));
  if (!(handRing.style === 'solid' && parseFloat(handRing.width) >= 2)) {
    problems.push(`${name}: hand card ring is ${handRing.style} ${handRing.width} (want solid >= 2px)`);
  }
  const barRing = await page.tabTo('#btn-confirm');
  await page.shot(join(SHOTS, `focus-action-${name}.png`));
  if (!(barRing.style === 'solid' && parseFloat(barRing.width) >= 2)) {
    problems.push(`${name}: action bar ring is ${barRing.style} ${barRing.width} (want solid >= 2px)`);
  }
  return { handRing, barRing };
}

async function main() {
  const own = !process.env.BASE;
  const srv = own ? await startServer() : null;
  const base = process.env.BASE || srv.base;
  const userDir = mkdtempSync(join(tmpdir(), 'focus-shot-chrome-'));
  let chrome = null;
  const problems = [];
  try {
    if (!(await waitForHealth(base))) throw new Error('server did not answer /api/health');
    const table = await seatTable(base);

    chrome = await launchChromium(userDir);
    const targets = await (await fetch(`http://127.0.0.1:${chrome.port}/json/list`)).json();
    const page = await Page.attach(targets.find((t) => t.type === 'page'));

    await openHostRoom(page, base, table);
    await table.deal();
    await waitForDealtBoard(page);

    // The blocked mark, before anything is played: the royal (JD for this seed) has
    // its suit's power blocked, and the royal itself wears the ⊘.
    const blocked = await page.eval("(() => { const m = document.querySelector('#enemy-card .royal-immunity'); return Boolean(m) && !m.classList.contains('power-broken') && /blocked/.test(m.title || ''); })()");
    if (!blocked) problems.push('the royal is not wearing its blocked immunity mark on the opening board');
    await page.viewport(1440, 900);
    await sleep(400);
    await page.shot(join(SHOTS, 'royal-immunity-blocked-1440.png'));
    await page.viewport(390, 844);
    await sleep(400);
    await page.shot(join(SHOTS, 'royal-immunity-blocked-390.png'));

    // Focus by keyboard, on the same live board. 1440 first, then a reload for the
    // phone width so the walk starts from a clean caret.
    const rings1440 = await focusShots(page, 1440, '1440', problems);
    await openHostRoom(page, base, table);
    await waitForDealtBoard(page);
    const rings390 = await focusShots(page, 390, '390', problems);

    // The broken mark, reached the only way the product reaches it: the host plays
    // the Jester through the hand and the Play button. The seat choice that follows
    // is left unanswered until both pictures are taken — a bot cannot act while the
    // Jester's player is choosing, so the royal cannot be killed mid-shot.
    //
    // The keyboard walk above armed a card to make Play live, and the selection still
    // holds it: cleared here the way a player clears it, with the peek's own remove
    // button, so the Jester is played as one card and not as a two-card combo.
    const cleared = await page.eval(`(() => {
      for (const b of document.querySelectorAll('#peek .pick-btn')) b.click();
      return document.querySelectorAll('#peek .peek-card').length;
    })()`);
    if (cleared !== 0) problems.push(`${cleared} card(s) still selected before the Jester play`);
    // A failure to reach the broken state is a FAIL row, not an abort: the focus
    // screens are already on disk and the report should say what did happen.
    try {
      const played = await page.eval(`(() => {
        const card = document.querySelector('#hand .card[data-card="J1"]') || document.querySelector('#hand .card[data-card="J2"]');
        if (!card) return 'no Jester in hand';
        card.click();
        return true;
      })()`);
      if (played !== true) problems.push(String(played));
      await sleep(300);
      const armed = await page.eval(`(() => { const b = document.querySelector('#btn-confirm'); return !b.disabled && /Play 1 card/.test(b.textContent) ? true : b.textContent; })()`);
      if (armed !== true) problems.push(`Play did not arm on the Jester: ${armed}`);
      else await page.eval(`document.querySelector('#btn-confirm').click(); true`);
      await waitFor(page, "document.querySelectorAll('.seat-choice-btn').length > 0", 60);
      await waitFor(page, "Boolean(document.querySelector('#enemy-card .royal-immunity.power-broken'))", 60);

      const broken = await page.eval(`(() => { const m = document.querySelector('#enemy-card .royal-immunity.power-broken'); return Boolean(m) && /live again/.test(m.title || ''); })()`);
      if (!broken) problems.push('the royal is not wearing its struck-through mark after the Jester');
      await page.viewport(1440, 900);
      await sleep(400);
      await page.shot(join(SHOTS, 'royal-immunity-broken-1440.png'));
      await page.viewport(390, 844);
      await sleep(400);
      await page.shot(join(SHOTS, 'royal-immunity-broken-390.png'));
      // Leave the table as a player would: answer the Jester's question.
      await page.eval("(() => { const b = document.querySelector('.seat-choice-btn'); if (b) b.click(); return true; })()");
    } catch (err) {
      problems.push(`the broken-immunity state was not reached: ${err && err.message ? err.message : err}`);
    }

    console.log(`hand ring 1440: ${rings1440.handRing.style} ${rings1440.handRing.width} ${rings1440.handRing.colour}`);
    console.log(`bar ring 1440:  ${rings1440.barRing.style} ${rings1440.barRing.width} ${rings1440.barRing.colour}`);
    console.log(`hand ring 390:  ${rings390.handRing.style} ${rings390.handRing.width} ${rings390.handRing.colour}`);
    console.log(`bar ring 390:   ${rings390.barRing.style} ${rings390.barRing.width} ${rings390.barRing.colour}`);

    if (problems.length) {
      console.log(problems.map((p) => 'FAIL ' + p).join('\n'));
      console.log('screens in ' + SHOTS);
      process.exitCode = 1;
      return;
    }
    console.log('PASS 8 focus/immunity screens in ' + SHOTS);
  } catch (err) {
    console.log('could not run: ' + (err && err.stack ? err.stack : err));
    process.exitCode = 2;
  } finally {
    if (chrome) try { process.kill(-chrome.proc.pid); } catch { /* gone */ }
    if (srv) try { process.kill(-srv.proc.pid); } catch { /* gone */ }
    await removeWithRetry(userDir);
    if (srv) await removeWithRetry(srv.data);
  }
}

main();
