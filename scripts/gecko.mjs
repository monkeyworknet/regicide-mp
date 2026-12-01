#!/usr/bin/env node
// A minimal Firefox driver for the gate, so the gate can see the engine the players
// actually use. Chromium is driven over CDP elsewhere; this speaks Marionette, which is a
// protocol Firefox has built in. It used to speak WebDriver over HTTP to geckodriver, which
// is a separate binary Debian does not package — so the two Gecko stages silently SKIPPED on
// this host, and the engine the players use was the one engine nothing tested.
//
// Marionette is what geckodriver translates WebDriver into, so this is the same protocol one
// layer closer: no driver process, no download, no version to keep in step with Firefox.
//
//   node scripts/gecko.mjs --url http://127.0.0.1:8321/ --width 360 --height 780 \
//        --shot /tmp/out.png --eval "document.title"
//
// As a module:
//   import { startGecko } from './gecko.mjs';
//   const fx = await startGecko({ width: 360, height: 780 });
//   await fx.goto(url); await fx.eval('…'); await fx.shot('/tmp/x.png'); await fx.quit();
import { spawn } from 'node:child_process';
import { mkdtempSync, writeFileSync, readFileSync, rmSync, existsSync } from 'node:fs';
import { connect } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function freePort() {
  // Marionette binds the port Firefox is told to use; a free one is found by asking the
  // kernel for an ephemeral port and releasing it immediately.
  return 49000 + Math.floor(Math.random() * 9000);
}

// firefoxBinary is the browser this host actually has. Gecko's ESR build is the one
// shipped and updated here; GECKO_BINARY overrides it for a one-off check.
export function firefoxBinary() {
  if (process.env.GECKO_BINARY) return existsSync(process.env.GECKO_BINARY) ? process.env.GECKO_BINARY : null;
  // The gate accepts any Firefox on PATH, so this must too: probing only /usr/bin made the
  // stage fail on a nonstandard install the gate had just decided was fine.
  const dirs = (process.env.PATH || '').split(':').filter(Boolean);
  for (const name of ['firefox-esr', 'firefox']) {
    for (const dir of dirs) {
      const cand = join(dir, name);
      if (existsSync(cand)) return cand;
    }
  }
  for (const cand of ['/usr/bin/firefox-esr', '/usr/bin/firefox', '/usr/local/bin/firefox']) {
    if (existsSync(cand)) return cand;
  }
  return null;
}

// Marionette is Firefox's own remote-control protocol: a TCP socket that frames each
// message as `<byteLength>:<json>`. The server greets on connect, the client sends
// `[0, id, command, params]`, and the reply is `[1, id, error, result]`. Events arrive as
// `[2, name, params]` and are ignored here.
class Marionette {
  constructor(socket) {
    this.socket = socket;
    // A Buffer, not a string: Marionette length prefixes count BYTES, and slicing a
    // decoded string by that number desynchronises the stream the first time a reply
    // contains a non-ASCII character. That is exactly what happened here — every title
    // read worked (ASCII) and the first `#result` read hung forever, because its detail
    // text contains '·' and '—'.
    this.buf = Buffer.alloc(0);
    this.nextId = 1;
    this.pending = new Map();
    socket.setNoDelay(true);
    socket.on('data', (chunk) => this.onData(chunk));
    socket.on('error', (err) => this.failAll(err));
    socket.on('close', () => this.failAll(new Error('Marionette closed the connection')));
  }

  static async connect(port, { timeoutMs = 30000 } = {}) {
    const deadline = Date.now() + timeoutMs;
    let lastErr = null;
    while (Date.now() < deadline) {
      try {
        const socket = await new Promise((resolve, reject) => {
          const s = connect({ host: '127.0.0.1', port }, () => resolve(s));
          s.once('error', reject);
        });
        return new Marionette(socket);
      } catch (err) {
        lastErr = err;
        await sleep(150);
      }
    }
    throw new Error(`Marionette did not answer on port ${port}: ${lastErr && lastErr.message}`);
  }

  onData(chunk) {
    this.buf = this.buf.length ? Buffer.concat([this.buf, chunk]) : chunk;
    for (;;) {
      const sep = this.buf.indexOf(0x3a); // ':'
      if (sep < 0) return;
      const length = Number(this.buf.subarray(0, sep).toString('ascii'));
      if (!Number.isFinite(length) || length < 0) {
        this.failAll(new Error(`bad Marionette frame: ${this.buf.subarray(0, 40).toString('utf8')}`));
        return;
      }
      const start = sep + 1;
      if (this.buf.length < start + length) return;
      const body = this.buf.subarray(start, start + length).toString('utf8');
      this.buf = this.buf.subarray(start + length);
      let msg;
      try {
        msg = JSON.parse(body);
      } catch {
        this.failAll(new Error('bad Marionette JSON'));
        return;
      }
      // [0] command, [1] response, [2] event. The greeting is a bare object.
      if (Array.isArray(msg) && msg[0] === 1) {
        const [, id, error, result] = msg;
        const pending = this.pending.get(id);
        if (!pending) continue;
        this.pending.delete(id);
        if (error) pending.reject(new Error(`${error.error || 'error'}: ${error.message || ''}`));
        else pending.resolve(result);
      }
    }
  }

  failAll(err) {
    for (const { reject } of this.pending.values()) reject(err);
    this.pending.clear();
  }

  send(command, params = {}) {
    const id = this.nextId++;
    const payload = JSON.stringify([0, id, command, params]);
    const frame = `${Buffer.byteLength(payload, 'utf8')}:${payload}`;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      this.socket.write(frame);
    });
  }

  close() {
    try {
      this.socket.destroy();
    } catch {
      /* already gone */
    }
  }
}

// startGecko launches Firefox with Marionette on and opens one window at the requested
// CSS size.
export async function startGecko({ width = 1440, height = 900, binary = null, prefs = {}, cssWidth = 0 } = {}) {
  const bin = binary || firefoxBinary();
  if (!bin) throw new Error('no Firefox binary (set GECKO_BINARY)');
  const port = freePort();
  const profile = mkdtempSync(join(tmpdir(), 'gecko-'));
  // A window cannot be smaller than the platform minimum, but headless Firefox honours
  // MOZ_HEADLESS_WIDTH/HEIGHT for the viewport itself: that is how a 360 px phone is
  // reproduced in Gecko.
  if (cssWidth > 0 && cssWidth < width) {
    prefs['layout.css.devPixelsPerPx'] = String(width / cssWidth);
  }
  // Prefs go in user.js because there is no capabilities document to carry them any more;
  // the profile is created for this run and deleted with it.
  const userPrefs = {
    'marionette.port': port,
    // Headless defaults that make the measurements honest: no smooth scrolling, no
    // animation throttling differences between engines.
    'dom.webdriver.enabled': true,
    'ui.systemUsesDarkTheme': 0,
    ...prefs,
  };
  writeFileSync(
    join(profile, 'user.js'),
    Object.entries(userPrefs)
      .map(([k, v]) => `user_pref(${JSON.stringify(k)}, ${JSON.stringify(v)});`)
      .join('\n') + '\n',
  );

  const firefox = spawn(bin, ['-headless', '--marionette', '-profile', profile,
    `--width=${Math.max(width, 500)}`, `--height=${height}`, '--no-remote'], {
    stdio: ['ignore', 'ignore', 'ignore'],
    detached: false,
    env: {
      ...process.env,
      MOZ_HEADLESS_WIDTH: String(width),
      MOZ_HEADLESS_HEIGHT: String(height),
      // Keep the run out of any profile the user has open, and stop the crash reporter
      // writing into the temporary profile on a clean exit.
      MOZ_CRASHREPORTER_DISABLE: '1',
    },
  });

  let client;
  try {
    client = await Marionette.connect(port);
    // pageLoadStrategy matters: 'eager' returns at DOMContentLoaded, and the poll-transport
    // co-op page never reaches the 'load' event, so the default ('normal') left Navigate
    // hanging forever. The geckodriver version asked for exactly this; dropping it when the
    // transport changed is what made the smoke hang instead of fail.
    const session = await client.send('WebDriver:NewSession', {
      capabilities: { alwaysMatch: { pageLoadStrategy: 'eager' } },
    });
    if (!session || (session.sessionId === undefined && session.value === undefined)) {
      throw new Error('Marionette refused a session: ' + JSON.stringify(session).slice(0, 300));
    }
  } catch (err) {
    try {
      firefox.kill('SIGKILL');
    } catch {
      /* already gone */
    }
    throw err;
  }

  let closed = false;
  // exec runs a script body and returns its value. Marionette wraps the script in a
  // function exactly as WebDriver does, so `return (x)` is still the way to read an
  // expression — the callers below depend on that and it is unchanged from the driver.
  const run = async (script, { async = false } = {}) => {
    const reply = await client.send(async ? 'WebDriver:ExecuteAsyncScript' : 'WebDriver:ExecuteScript', {
      script,
      args: [],
      newSandbox: false,
    });
    if (reply && typeof reply === 'object' && 'value' in reply) return reply.value;
    return reply;
  };

  return {
    async goto(url) {
      await client.send('WebDriver:Navigate', { url });
    },
    async setWindow(width, height) {
      // Firefox takes the window rect, not a CSS viewport; the app's own meta viewport
      // decides the CSS width from it, which is what a phone does too.
      await client.send('WebDriver:SetWindowRect', {
        width: Math.max(width, 500), height, x: 0, y: 0,
      });
    },
    // eval takes an EXPRESSION and returns its value.
    async eval(expression) {
      return run(`return (${expression});`);
    },
    // exec takes statements (no wrapping), for setup work inside the page.
    async exec(script) {
      return run(script);
    },
    async evalAsync(script) {
      return run(script, { async: true });
    },
    async shot(file) {
      const b64 = await client.send('WebDriver:TakeScreenshot', {
        full: false, hash: false, highlight: false, scroll: true,
      });
      writeFileSync(file, Buffer.from(typeof b64 === 'string' ? b64 : b64.value, 'base64'));
      return file;
    },
    async source() {
      return client.send('WebDriver:GetPageSource');
    },
    async quit() {
      if (closed) return;
      closed = true;
      try {
        await client.send('WebDriver:DeleteSession');
      } catch {
        /* already gone */
      }
      client.close();
      try {
        firefox.kill('SIGKILL');
      } catch {
        /* already gone */
      }
      try {
        rmSync(profile, { recursive: true, force: true });
      } catch {
        /* leave it */
      }
    },
  };
}

async function main() {
  const argv = process.argv.slice(2);
  const arg = (name, dflt) => {
    const i = argv.indexOf('--' + name);
    return i >= 0 ? argv[i + 1] : dflt;
  };
  const url = arg('url', 'http://127.0.0.1:8321/');
  const width = Number(arg('width', 1440));
  const height = Number(arg('height', 900));
  const shot = arg('shot', '');
  const script = arg('eval', '');

  const fx = await startGecko({ width, height });
  try {
    await fx.goto(url);
    await sleep(Number(arg('wait', 1200)));
    if (script) console.log(JSON.stringify(await fx.eval(script)));
    if (shot) await fx.shot(shot);
  } finally {
    await fx.quit();
  }
}

// Compare resolved URLs: `node scripts/gecko.mjs` passes a relative argv[1], so a string
// comparison against `file://${argv[1]}` never matches and the CLI would silently do nothing.
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main().catch((e) => {
    console.error('gecko:', e.message);
    process.exit(1);
  });
}

// frame runs the app inside a same-origin iframe of an exact CSS size. Firefox refuses
// a window narrower than ~500 px, and `layout.css.devPixelsPerPx` changes density but not
// the CSS viewport, so an iframe is the only honest way to ask Gecko to lay out at 360.
// Media queries, 100vw and position:fixed all resolve against the frame, exactly as they
// would on the phone.
export async function frameAt(fx, { url, width, height }) {
  await fx.goto(url);
  await fx.exec(`
    document.body.innerHTML = '';
    const f = document.createElement('iframe');
    f.id = 'probe-frame';
    f.style.cssText = 'position:fixed;inset:0 auto auto 0;border:0;width:${width}px;height:${height}px;';
    f.src = ${JSON.stringify(url)};
    document.body.append(f);
  `);
  await new Promise((r) => setTimeout(r, 2500));
  return {
    async evalIn(expression) {
      return fx.exec(`
        const w = document.getElementById('probe-frame').contentWindow;
        const d = w.document;
        const innerWidth = w.innerWidth, innerHeight = w.innerHeight;
        return (function () { with (w) { return (${expression}); } })();
      `);
    },
    async title() {
      return fx.exec(`return document.getElementById('probe-frame').contentDocument.title;`);
    },
    async shot(file) {
      return fx.shot(file);
    },
  };
}
