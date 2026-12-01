// A returning player must get working menus. This loads the page TWICE with one persistent profile — so
// the second load is served from the browser's cache — and asserts the shell is functional each time.
//
// It exists because a CDN rewrote our no-cache to max-age=14400 for .js, a browser paired a fresh
// index.html with a stale app.js, and the page came up with no working menus while every other check
// passed: the old gate always ran a fresh profile against the origin, so it never had a cache to be wrong
// about. Build-stamped asset URLs are the fix; this is the check that would have caught the bug.
import { spawn } from 'node:child_process';
import { mkdtempSync, readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const BASE = process.argv[2] || 'http://127.0.0.1:8123';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const profile = mkdtempSync(join(tmpdir(), 'warm-'));
const chrome = spawn('chromium', ['--headless=new', '--no-sandbox', '--disable-gpu', '--hide-scrollbars',
  '--remote-debugging-port=0', `--user-data-dir=${profile}`, 'about:blank'],
  { stdio: ['ignore', 'ignore', 'pipe'], detached: true });

let port = 0;
for (let i = 0; i < 200 && !port; i++) {
  await sleep(100);
  try {
    const t = readFileSync(join(profile, 'DevToolsActivePort'), 'utf8').split('\n');
    if (t[0] && t[1]) port = Number(t[0]);
  } catch { /* not up yet */ }
}
const targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
const ws = new WebSocket(targets.find((t) => t.type === 'page').webSocketDebuggerUrl);
let id = 0;
const pending = new Map();
ws.addEventListener('message', (ev) => {
  const m = JSON.parse(ev.data);
  const slot = m.id && pending.get(m.id);
  if (!slot) return;
  pending.delete(m.id);
  m.error ? slot.reject(new Error(JSON.stringify(m.error))) : slot.resolve(m.result);
});
await new Promise((res, rej) => {
  ws.addEventListener('open', res, { once: true });
  ws.addEventListener('error', rej, { once: true });
});
const send = (method, params = {}) => {
  const i = ++id;
  ws.send(JSON.stringify({ id: i, method, params }));
  return new Promise((resolve, reject) => pending.set(i, { resolve, reject }));
};
const evaluate = async (expr) => {
  const r = await send('Runtime.evaluate', { expression: expr, awaitPromise: true, returnByValue: true });
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || 'eval failed');
  return r.result.value;
};
await send('Page.enable');
await send('Runtime.enable');

const failures = [];
for (const load of [1, 2]) {
  await send('Page.navigate', { url: BASE + '/' });
  for (let i = 0; i < 100; i++) {
    await sleep(150);
    if ((await evaluate('document.readyState').catch(() => '')) === 'complete') break;
  }
  await sleep(1200);
  const state = await evaluate(`(() => {
    const nav = document.querySelector('#btn-nav');
    const shell = document.querySelector('#setup');
    return {
      menuShown: nav ? !nav.hidden : false,
      shellVisible: shell ? !shell.hidden : false,
      before: document.querySelector('#btn-history') ? !document.querySelector('#btn-history').hidden : null,
      build: (document.querySelector('script[src*="/v/"]') || {}).src || '',
    };
  })()`);
  // Open the menu the way a player does, then look inside it.
  await evaluate(`document.querySelector('#btn-nav').click()`);
  await sleep(500);
  const menu = await evaluate(`(() => {
    const root = document.querySelector('#overlay-root');
    return root ? (root.textContent || '') : '';
  })()`);
  const ok = state.menuShown && state.shellVisible && /Rules/.test(menu) && /Settings/.test(menu)
    && state.before === false && /\/v\/[0-9a-f]{12}\/app\.js/.test(state.build);
  if (!ok) {
    failures.push(`load ${load}: ${JSON.stringify({ ...state, menu: menu.slice(0, 60) })}`);
  }
  await evaluate(`(() => { const x = document.querySelector('#overlay-root button'); if (x) x.click(); })()`);
  await sleep(200);
}
try { process.kill(-chrome.pid); } catch { /* already gone */ }

if (failures.length) {
  console.log('warm cache check FAILED');
  for (const f of failures) console.log(' ', f);
  process.exit(1);
}
console.log('warm cache check PASSED: two loads, one profile, menus work both times');
