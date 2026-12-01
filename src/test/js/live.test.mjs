// Unit tests for the stream client: the frame parser, the gap repair, and the
// terminal cases. These import the module the browser loads.
import test from 'node:test';
import assert from 'node:assert/strict';

import { createFrameParser, createLive } from '../../regicide/server/web/live.js';

test('the parser reassembles a frame split across chunks', () => {
  const seen = [];
  const feed = createFrameParser((e) => seen.push(e));
  feed('id: 4\nevent: state\nda');
  feed('ta: {"seq":4}\n\n');
  assert.equal(seen.length, 1);
  assert.equal(seen[0].event, 'state');
  assert.equal(seen[0].data.seq, 4);
  assert.equal(seen[0].id, '4');
});

test('the parser handles several frames in one chunk and ignores comments', () => {
  const seen = [];
  const feed = createFrameParser((e) => seen.push(e));
  feed(': ping\n\nevent: presence\ndata: {"seats":[]}\n\nevent: state\ndata: {"seq":2}\n\n');
  assert.equal(seen.length, 2);
  assert.equal(seen[0].event, 'presence');
  assert.equal(seen[1].data.seq, 2);
});

test('a truncated frame is dropped, never half-applied', () => {
  const seen = [];
  const feed = createFrameParser((e) => seen.push(e));
  feed('event: state\ndata: {"seq":2,"state":{"hand":[1,2]\n\n');
  assert.equal(seen.length, 0, 'invalid JSON must not reach the caller');
});

// A fetch stub that answers with one SSE body then closes. A refused connection can
// carry the server's JSON error body, which is what names the credential.
function streamFetch(body, { status = 200, error = null } = {}) {
  const calls = [];
  const fn = async (url, init) => {
    calls.push({ url, init });
    if (status !== 200) return { status, ok: false, body: null, json: async () => error };
    const encoder = new TextEncoder();
    const chunks = Array.isArray(body) ? body : [body];
    let i = 0;
    return {
      status: 200,
      ok: true,
      body: {
        getReader() {
          return {
            async read() {
              if (i >= chunks.length) return { done: true, value: undefined };
              const value = encoder.encode(chunks[i++]);
              return { done: false, value };
            },
          };
        },
      },
    };
  };
  return { fn, calls };
}

const settle = () => new Promise((r) => setTimeout(r, 30));

test('state frames reach onState, presence never does', async () => {
  const states = [];
  const presence = [];
  const statuses = [];
  const { fn, calls } = streamFetch([
    'event: state\nid: 1\ndata: {"seq":1,"lobby":true,"room":{"code":"ABCDE"}}\n\n',
    'event: presence\ndata: {"seats":[{"seat":0,"x":0.2,"y":0.3}]}\n\n',
    'event: state\nid: 2\ndata: {"seq":2}\n\n',
  ]);
  const live = createLive({
    url: '/api/rooms/ABCDE/stream',
    headers: () => ({ 'X-Regicide-Seat': '0:tok' }),
    onState: (f) => states.push(f),
    onPresence: (f) => presence.push(f),
    onStatus: (s) => statuses.push(s),
    fetchImpl: fn,
  });
  live.start();
  await settle();
  assert.deepEqual(states.map((s) => s.seq), [1, 2]);
  assert.equal(presence.length, 1, 'presence is routed separately');
  assert.equal(presence[0].seats[0].x, 0.2);
  assert.equal(calls[0].init.headers['X-Regicide-Seat'], '0:tok', 'the seat travels in a header');
  assert.ok(statuses.includes('live'));
  live.stop();
});

test('a skipped sequence asks for a repair before applying', async () => {
  let repairs = 0;
  const states = [];
  const { fn } = streamFetch([
    'event: state\nid: 5\ndata: {"seq":5}\n\n',
    'event: state\nid: 9\ndata: {"seq":9}\n\n',
  ]);
  const live = createLive({
    url: '/x',
    onState: (f) => states.push(f.seq),
    repair: () => {
      repairs += 1;
    },
    fetchImpl: fn,
  });
  live.start();
  await settle();
  assert.deepEqual(states, [5, 9]);
  assert.equal(repairs, 1, 'seq 5 -> 9 is a gap and must be repaired');
  live.stop();
});

test('a dead credential ends the stream instead of reconnecting forever', async () => {
  const statuses = [];
  const { fn } = streamFetch('', { status: 401, error: { error: 'seat_required' } });
  const live = createLive({
    url: '/x',
    onStatus: (s, info) => statuses.push({ s, info }),
    fetchImpl: fn,
  });
  live.start();
  await settle();
  assert.equal(live.stopped, true);
  // 'ended', not 'offline': the tab must show the lost-seat screen, not a chip that
  // can never recover (playtest 3, seat identity). The body is what says the seat is
  // the thing that failed — a bare 401 is weather.
  assert.deepEqual(statuses.map((x) => x.s), ['ended']);
  assert.equal(statuses[0].info.outcome, 'seat_lost');
});

test('a 401 with a body this build does not know keeps the seat and retries', async () => {
  // A proxy, an old server, or a code added after this build: the stream is not an
  // authorisation decision by default (ADR-018 item 5).
  const statuses = [];
  const { fn } = streamFetch('', { status: 401, error: { error: 'session_rotated' } });
  const live = createLive({
    url: '/x',
    backoff: [500],
    onStatus: (s) => statuses.push(s),
    fetchImpl: fn,
  });
  live.start();
  await new Promise((r) => setTimeout(r, 60));
  assert.equal(live.stopped, false, 'an unknown 401 body must not end the seat');
  assert.ok(statuses.includes('reconnecting'), JSON.stringify(statuses));
  assert.ok(!statuses.includes('ended'), JSON.stringify(statuses));
  live.stop();
});

test('a 404 is the room, and it ends the stream', async () => {
  const statuses = [];
  const { fn } = streamFetch('', { status: 404, error: { error: 'room not found' } });
  const live = createLive({ url: '/x', onStatus: (s, info) => statuses.push({ s, info }), fetchImpl: fn });
  live.start();
  await settle();
  assert.equal(live.stopped, true);
  assert.equal(statuses.at(-1).info.outcome, 'room_gone');
});

test('a bare 403 keeps the seat and retries, not a taken seat', async () => {
  // ADR-018 authorises seat loss for the seat_removed bye and a 401 whose body names
  // the credential. An auth proxy's 403 is weather: it must never end this stream as
  // a lost seat. This case used to pin the opposite, which was the regression.
  const statuses = [];
  const { fn } = streamFetch('', { status: 403 });
  const live = createLive({ url: '/x', backoff: [500], onStatus: (s, info) => statuses.push({ s, info }), fetchImpl: fn });
  live.start();
  await settle();
  assert.equal(live.stopped, false, 'a 403 must not end the seat');
  assert.ok(statuses.some((x) => x.s === 'reconnecting'), JSON.stringify(statuses));
  assert.ok(!statuses.some((x) => x.s === 'ended' && x.info.outcome === 'seat_lost'), JSON.stringify(statuses));
  live.stop();
});

test('a 404 with a seat_required body is still a room verdict', async () => {
  // The status decides which verdict a body can carry: these words at 404 belong to
  // the room's answer, not to a credential the server rejected.
  const statuses = [];
  const { fn } = streamFetch('', { status: 404, error: { error: 'seat_required' } });
  const live = createLive({ url: '/x', onStatus: (s, info) => statuses.push({ s, info }), fetchImpl: fn });
  live.start();
  await settle();
  assert.equal(live.stopped, true);
  assert.equal(statuses.at(-1).info.outcome, 'room_gone');
});

test('a bye closes the stream and says why', async () => {
  const statuses = [];
  const { fn } = streamFetch('event: bye\ndata: {"reason":"cancelled"}\n\n');
  const live = createLive({
    url: '/x',
    onStatus: (s, info) => statuses.push({ s, info }),
    fetchImpl: fn,
  });
  live.start();
  await settle();
  assert.equal(live.stopped, true);
  assert.deepEqual(statuses.at(-1), { s: 'ended', info: { outcome: 'room_gone', reason: 'cancelled' } });
});

test('a ten-minute soft close reconnects and keeps the seat', async () => {
  // The server ends every stream after streamSoftLife with reason "reconnect". That
  // must not be terminal: before this the client reported 'ended', the room forgot
  // the seat, and the board froze while the table played on.
  let calls = 0;
  const statuses = [];
  const encoder = new TextEncoder();
  const fn = async () => {
    calls += 1;
    const body =
      calls === 1
        ? 'event: bye\ndata: {"reason":"reconnect"}\n\n'
        : 'event: state\ndata: {"seq":2,"room":{"code":"AAAA"}}\n\n';
    let sent = false;
    return {
      status: 200,
      ok: true,
      body: {
        getReader: () => ({
          read: async () => {
            if (sent) return { done: true, value: undefined };
            sent = true;
            return { done: false, value: encoder.encode(body) };
          },
        }),
      },
    };
  };
  const live = createLive({ url: '/x', onStatus: (s) => statuses.push(s), fetchImpl: fn });
  live.start();
  await new Promise((r) => setTimeout(r, 400));
  assert.ok(calls >= 2, 'the stream must reconnect after a soft close');
  assert.notEqual(live.stopped, true, 'a soft close must not end the seat');
  assert.ok(!statuses.includes('ended'), 'a soft close must never report ended');
  live.stop();
});

test('a real bye is still terminal', async () => {
  const statuses = [];
  const { fn } = streamFetch('event: bye\ndata: {"reason":"closed"}\n\n');
  const live = createLive({ url: '/x', onStatus: (s) => statuses.push(s), fetchImpl: fn });
  live.start();
  await settle();
  assert.equal(live.stopped, true);
});

test('a shutdown bye reconnects rather than costing the seat', async () => {
  // The server is going away, not the seat: the tab says reconnecting and comes back.
  let calls = 0;
  const statuses = [];
  const encoder = new TextEncoder();
  const fn = async () => {
    calls += 1;
    const body = calls === 1 ? 'event: bye\ndata: {"reason":"shutdown"}\n\n' : '';
    let sent = false;
    return {
      status: 200,
      ok: true,
      body: {
        getReader: () => ({
          read: async () => {
            if (sent) return { done: true, value: undefined };
            sent = true;
            return { done: false, value: encoder.encode(body) };
          },
        }),
      },
    };
  };
  const live = createLive({ url: '/x', backoff: [1], onStatus: (s) => statuses.push(s), fetchImpl: fn });
  live.start();
  await new Promise((r) => setTimeout(r, 80));
  assert.ok(calls >= 2, `no retry after shutdown: ${calls}`);
  assert.ok(!statuses.includes('ended'), JSON.stringify(statuses));
  assert.ok(statuses.includes('reconnecting'), JSON.stringify(statuses));
  live.stop();
});

test('a network failure reports reconnecting and retries with backoff', async () => {
  let attempts = 0;
  const statuses = [];
  const fn = async () => {
    attempts += 1;
    throw new Error('network down');
  };
  const live = createLive({ url: '/x', onStatus: (s) => statuses.push(s), fetchImpl: fn });
  live.start();
  await settle();
  assert.equal(attempts, 1);
  assert.ok(statuses.includes('reconnecting'));
  assert.equal(live.stopped, false, 'a transient failure keeps trying');
  live.stop();
});

test('the retry ladder is bounded: the cap reports offline and keeps the seat', async () => {
  // A dead server must not spin for ever behind a chip that never says so. The cap is
  // the difference between 'reconnecting' and 'the table stopped answering'.
  const statuses = [];
  const fn = async () => {
    throw new Error('network down');
  };
  const live = createLive({
    url: '/x',
    backoff: [1],
    maxRetries: 2,
    onStatus: (s, info) => statuses.push({ s, info }),
    fetchImpl: fn,
  });
  live.start();
  await new Promise((r) => setTimeout(r, 80));
  assert.equal(live.stopped, true, `still retrying: ${JSON.stringify(statuses)}`);
  const last = statuses.at(-1);
  assert.equal(last.s, 'offline');
  assert.equal(last.info.exhausted, true);
});

test('repeated empty 200 streams spend the cap instead of spinning at 4 Hz', async () => {
  // A proxy can accept a stream and close it without a bye. That is a dropped stream,
  // not a verdict and not a fresh connection: it must go through schedule() like any
  // other transient failure, or the tab retries for ever and never says 'offline'.
  let calls = 0;
  const statuses = [];
  const fn = async () => {
    calls += 1;
    return {
      status: 200,
      ok: true,
      body: { getReader: () => ({ read: async () => ({ done: true, value: undefined }) }) },
    };
  };
  const live = createLive({
    url: '/x',
    backoff: [1],
    maxRetries: 2,
    onStatus: (s, info) => statuses.push({ s, info }),
    fetchImpl: fn,
  });
  live.start();
  // Longer than three 250 ms spins: with the old raw timer the cap is never reached.
  await new Promise((r) => setTimeout(r, 900));
  assert.equal(calls, 3, `the 250 ms spin made ${calls} calls, not a capped ladder`);
  assert.equal(live.stopped, true, 'an empty stream must count as a failed attempt');
  assert.equal(statuses.at(-1).s, 'offline', JSON.stringify(statuses.map((x) => x.s)));
  assert.equal(statuses.at(-1).info.exhausted, true);
  assert.ok(!statuses.some((x) => x.s === 'ended'), 'the seat was never rejected');
});

test('a transient failure that heals reports live again', async () => {
  let calls = 0;
  const statuses = [];
  const encoder = new TextEncoder();
  const fn = async () => {
    calls += 1;
    if (calls === 1) throw new Error('network down');
    let sent = false;
    return {
      status: 200,
      ok: true,
      body: {
        getReader: () => ({
          read: async () => {
            if (sent) return new Promise(() => {});
            sent = true;
            return { done: false, value: encoder.encode('event: presence\ndata: {"seats":[]}\n\n') };
          },
        }),
      },
    };
  };
  const live = createLive({ url: '/x', backoff: [1], onStatus: (s) => statuses.push(s), fetchImpl: fn });
  live.start();
  await new Promise((r) => setTimeout(r, 60));
  assert.deepEqual(statuses, ['reconnecting', 'live'], JSON.stringify(statuses));
  live.stop();
});

test('a silent stream is declared offline by the watchdog', async () => {
  // Campaign B13: a network drop left the SSE reader hanging for minutes, so the board
  // froze with no connection chip. The server's presence heartbeat is every 60 ms; a
  // stream that says nothing for idleMs is dead and must surface as offline.
  const statuses = [];
  const live = createLive({
    url: '/api/rooms/AAAAA/stream',
    headers: () => ({}),
    idleMs: 20,
    fetchImpl: async () => ({
      ok: true,
      status: 200,
      body: { getReader: () => ({ read: () => new Promise(() => {}) }) },
    }),
    onStatus: (s) => statuses.push(s),
  });
  live.start();
  await new Promise((r) => setTimeout(r, 70));
  live.stop();
  assert.ok(statuses.includes('live'), JSON.stringify(statuses));
  assert.ok(statuses.includes('reconnecting'), JSON.stringify(statuses));
});

test('the watchdog does not fire after stop', async () => {
  const statuses = [];
  const live = createLive({
    url: '/api/rooms/AAAAA/stream',
    headers: () => ({}),
    idleMs: 10,
    fetchImpl: async () => ({
      ok: true,
      status: 200,
      body: { getReader: () => ({ read: () => new Promise(() => {}) }) },
    }),
    onStatus: (s) => statuses.push(s),
  });
  live.start();
  live.stop();
  await new Promise((r) => setTimeout(r, 40));
  assert.ok(!statuses.includes('reconnecting'), JSON.stringify(statuses));
});

test('a watchdog expiry cannot arm a second timer on top of a pending retry', async () => {
  // The silence watchdog is armed by the live connection and the failure path does
  // not clear it, so it can expiry while the retry ladder is already waiting — the 15 s
  // rung is longer than the 12 s silence. schedule() used to keep the pending timer,
  // so the watchdog's call queued a second connect(), the id was overwritten, and two
  // readers shared one controller: stop() could only abort the newest.
  let calls = 0;
  let liveAttempts = 0;
  let peak = 0;
  const fn = async () => {
    calls += 1;
    const mine = calls;
    liveAttempts += 1;
    peak = Math.max(peak, liveAttempts);
    if (mine === 1) {
      // A live stream whose reader dies at once, so the watchdog armed at connect is
      // still pending when the retry ladder takes over.
      return {
        status: 200,
        ok: true,
        body: {
          getReader: () => ({
            read: async () => {
              liveAttempts -= 1;
              throw new Error('link died');
            },
          }),
        },
      };
    }
    // Later attempts hang, so two live readers would both be counted.
    return {
      status: 200,
      ok: true,
      body: { getReader: () => ({ read: () => new Promise(() => {}) }) },
    };
  };
  const live = createLive({
    url: '/x',
    idleMs: 60,
    backoff: [200],
    fetchImpl: fn,
    onStatus: () => {},
  });
  live.start();
  await new Promise((r) => setTimeout(r, 420));
  live.stop();
  assert.equal(calls, 2, `the watchdog queued an extra attempt: ${calls} calls, peak ${peak} readers`);
  assert.equal(peak, 1, `two readers were live at once: peak ${peak}`);
});

test('a watchdog left over from a dead connection cannot spend the retry cap', async () => {
  // The watchdog armed by a live connection outlived it: when the reader ended, the
  // failure path queued a retry and left the silence timer running. It then fired into
  // that wait, dropped the pending rung and queued another while `attempt` climbed a
  // second time, so the tab gave up after fewer real attempts than the ladder allows
  // (T1.2c P2-1). Every attempt here ends at once, so the only thing that can fire
  // between rungs is that leftover watchdog.
  let calls = 0;
  const statuses = [];
  const fn = async () => {
    calls += 1;
    return {
      status: 200,
      ok: true,
      body: { getReader: () => ({ read: async () => ({ done: true, value: undefined }) }) },
    };
  };
  const live = createLive({
    url: '/x',
    idleMs: 120,
    backoff: [10, 600],
    maxRetries: 2,
    onStatus: (s, info) => statuses.push({ s, info }),
    fetchImpl: fn,
  });
  live.start();
  // Long enough for the 600 ms rung to run: the cap is spent by three real attempts.
  await new Promise((r) => setTimeout(r, 1000));
  live.stop();
  assert.equal(calls, 3, `the watchdog spent the cap: ${calls} attempts, not the ladder's 3`);
  const offline = statuses.filter((x) => x.s === 'offline');
  assert.equal(offline.length, 1, JSON.stringify(statuses.map((x) => x.s)));
  assert.equal(offline[0].info.exhausted, true);
});
