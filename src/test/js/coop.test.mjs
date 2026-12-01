// Unit tests for the co-op client module: the action path, the authority rules on
// adopt(), and the polling scheduler. These import the file the browser loads, so a
// regression in the co-op client breaks the gate instead of only the table.
//
// The action path is the F-1 regression test: for one release the whole co-op client
// was reported playable while act() still posted to a solo session nobody had.
import test from 'node:test';
import assert from 'node:assert/strict';

import {
  coop, adopt, adoptFrame, play, watch, createPoller, backoffMs, POLL_INTERVAL,
  storeSeat, loadSeat, forgetSeat, returnSeat, returnToOwnSeat, startPolling, startStreaming, stopStreaming,
  applyOutcome, stateBehindNotice, STATE_BEHIND_NOTICE,
} from '../../regicide/server/web/coop.js';
import { SEAT_LOST } from '../../regicide/server/web/transport.js';

// reset puts the module back to a known table between tests: it is a singleton.
function reset(extra = {}) {
  Object.assign(coop, {
    code: '', seat: -1, token: '', watchId: '', watchingAs: -1,
    room: null, state: null, lobby: true, error: '', status: '', seq: 0, poll: 0,
    eventSeq: 0, lastEvents: [], pendingReveal: null, stateBehind: false,
  }, extra);
}

// T2.4: the saved-state note is one pure decision, shared by the browser and this file.
test('stateBehindNotice: a flagged seat is told, a spectator and a clean table are not', () => {
  assert.equal(stateBehindNotice({ stateBehind: true, seat: 0 }), STATE_BEHIND_NOTICE);
  assert.equal(stateBehindNotice({ stateBehind: true, seat: 3 }), STATE_BEHIND_NOTICE, 'every seat is told');
  assert.equal(stateBehindNotice({ stateBehind: true, seat: -1 }), '', 'a spectator has no seat');
  assert.equal(stateBehindNotice({ stateBehind: false, seat: 0 }), '', 'a caught-up table has nothing to say');
  assert.equal(stateBehindNotice({ stateBehind: true }), STATE_BEHIND_NOTICE, 'a solo player has no seat and is still told');
  assert.equal(stateBehindNotice({ stateBehind: true, seat: 0, spectator: true }), '', 'the spectator flag wins over a seat');
  assert.equal(stateBehindNotice(null), '');
  // The copy is the promise, so it claims only what holds in every case: the file is
  // behind and a later save closes the gap. Never "your next action" — a still-full queue
  // refuses that confirmed write and the toast under this line says the move could not be
  // saved — and nothing about what is lost, which is only true while the process lives.
  assert.match(STATE_BEHIND_NOTICE, /saved copy is behind the table/);
  assert.match(STATE_BEHIND_NOTICE, /the next save catches it up/);
  assert.doesNotMatch(STATE_BEHIND_NOTICE, /your next action/);
  assert.doesNotMatch(STATE_BEHIND_NOTICE, /Nothing you did is lost/);
  assert.doesNotMatch(STATE_BEHIND_NOTICE, /error/i);
});

test('adopt carries the saved-state flag, and an answer without it clears it', () => {
  reset();
  adopt({ code: 'ABCDE', seat: 0, token: 't', seq: 4, stateBehind: true });
  assert.equal(coop.stateBehind, true, 'the flag a seat answer carries is kept');
  assert.equal(stateBehindNotice(coop), STATE_BEHIND_NOTICE, 'and it draws the line');
  // The catch-up write landed, so the next answer for the seat has no flag: the line goes.
  adopt({ code: 'ABCDE', seat: 0, token: 't', seq: 4 });
  assert.equal(coop.stateBehind, false);
  assert.equal(stateBehindNotice(coop), '');
  // A stale answer may not clear a fresh warning: adopt drops it whole at a lower seq.
  adopt({ code: 'ABCDE', seat: 0, token: 't', seq: 10, stateBehind: true });
  adopt({ code: 'ABCDE', seat: 0, token: 't', seq: 9 });
  assert.equal(coop.stateBehind, true, 'an in-flight older answer cleared a newer warning');
});

test('adoptFrame carries the saved-state flag from a stream frame', () => {
  reset();
  adopt({ code: 'ABCDE', seat: 0, token: 't', seq: 3 });
  adoptFrame({ code: 'ABCDE', seq: 4, seat: 0, room: { code: 'ABCDE' }, lobby: false, stateBehind: true });
  assert.equal(coop.stateBehind, true);
  adoptFrame({ code: 'ABCDE', seq: 5, seat: 0, room: { code: 'ABCDE' }, lobby: false });
  assert.equal(coop.stateBehind, false, 'a frame from the caught-up table clears it');
});

// fakeFetch records calls and answers with one canned response.
function fakeFetch(responses) {
  const calls = [];
  const queue = [...responses];
  const fn = async (url, init) => {
    calls.push({ url, method: (init && init.method) || 'GET', headers: (init && init.headers) || {}, body: init && init.body });
    const next = queue.length > 1 ? queue.shift() : queue[0];
    return {
      ok: next.status >= 200 && next.status < 300,
      status: next.status,
      headers: { get: () => next.retryAfter || null },
      json: async () => next.body,
    };
  };
  return { fn, calls };
}

test('a fresh join never replays the log as reveals; a forward frame does', () => {
  // Joining or reloading mid-game hands over the last 40 log lines. The reveal feed
  // must start at the current sequence, not replay the whole window: the guard is
  // `coop.eventSeq && data.seq > coop.eventSeq` in adopt().
  reset();
  const events = [
    { turn: 1, type: 'play', seat: 0, cards: ['10C'], amount: 20 },
    { turn: 1, type: 'defeat', cards: ['JS'], amount: 20, note: 'exact' },
    { turn: 1, type: 'enemy_reveal', cards: ['JH'], seat: 1 },
  ];
  adopt({ code: 'ABCDE', seat: 0, token: 't', seq: 12, state: { events } });
  assert.equal(coop.pendingReveal, null, 'a join must not queue a reveal');
  assert.equal(coop.eventSeq, 12);

  // The same sequence arriving again (a poll of the frame just adopted) is not news.
  adopt({ code: 'ABCDE', seat: 0, token: 't', seq: 12, state: { events } });
  assert.equal(coop.pendingReveal, null, 'the same frame is not news');

  // A forward frame offers only its fresh suffix: one defeat, not the old window.
  adopt({
    code: 'ABCDE', seat: 0, token: 't', seq: 13,
    state: { events: [...events, { turn: 2, type: 'defeat', cards: ['JH'], amount: 20 }] },
  });
  assert.ok(coop.pendingReveal, 'a forward frame queues its news');
  assert.equal(coop.pendingReveal.seq, 13);
  assert.deepEqual(
    coop.pendingReveal.events.map((e) => e.type),
    ['defeat'],
    'only the suffix is offered to the reveal queue',
  );
});

test('adopt is authoritative: a seat never keeps a view-as', () => {
  reset({ watchingAs: 2, spectator: true });
  adopt({ code: 'ABCDE', seat: 0, spectator: false, watchingAs: 3, seq: 5 });
  assert.equal(coop.watchingAs, -1, 'a seat must not look through another hand');
  assert.equal(coop.seq, 5);
});

test('adopt takes the server\'s clamped view-as for a spectator', () => {
  reset();
  adopt({ code: 'ABCDE', seat: -1, spectator: true, watchingAs: 2, seq: 4 });
  assert.equal(coop.watchingAs, 2);
  // The host switched hands off: the server says -1, and it wins over whatever the
  // tab remembered (F-12).
  adopt({ code: 'ABCDE', seat: -1, spectator: true, watchingAs: -1, seq: 5 });
  assert.equal(coop.watchingAs, -1);
});

test('a deliberate room switch forgets the previous room entirely', () => {
  reset({ code: 'AAAAA', seq: 9, room: { code: 'AAAAA' }, state: { turnNo: 3 }, lobby: false });
  adopt({ code: 'BBBBB', seq: 1, lobby: true, room: { code: 'BBBBB' } }, { switchRoom: true });
  assert.equal(coop.code, 'BBBBB');
  assert.equal(coop.state, null, 'the old board must not survive a room change');
  assert.equal(coop.seq, 1, 'the old sequence must not survive a room change');
  assert.equal(coop.lobby, true);
  assert.equal(coop.room.code, 'BBBBB', 'the old room object must not survive a room change');
});

test('play posts the action to the room with this seat and sequence', async () => {
  reset({ code: 'ABCDE', seat: 1, token: 'tok', seq: 7, lobby: false });
  const { fn, calls } = fakeFetch([{ status: 200, body: { code: 'ABCDE', seat: 1, seq: 8, state: { turnNo: 1 } } }]);
  const realFetch = globalThis.fetch;
  globalThis.fetch = fn;
  try {
    await play({ type: 'play', cardIds: ['s5'] }, 'act-1');
  } finally {
    globalThis.fetch = realFetch;
  }
  assert.equal(calls.length, 1);
  assert.equal(calls[0].method, 'POST');
  assert.equal(calls[0].url, '/api/rooms/ABCDE/actions');
  assert.equal(calls[0].headers['X-Regicide-Seat'], '1:tok');
  const body = JSON.parse(calls[0].body);
  assert.equal(body.actionId, 'act-1');
  assert.equal(body.expectedSeq, 7);
  assert.deepEqual(body.action, { type: 'play', cardIds: ['s5'] });
  assert.equal(coop.seq, 8, 'the answer is adopted');
});

test('play never posts to the solo session route', async () => {
  reset({ code: 'ABCDE', seat: 0, token: 'tok', seq: 2, lobby: false });
  const { fn, calls } = fakeFetch([{ status: 200, body: { code: 'ABCDE', seat: 0, seq: 3 } }]);
  const realFetch = globalThis.fetch;
  globalThis.fetch = fn;
  try {
    await play({ type: 'yield' }, 'act-2');
  } finally {
    globalThis.fetch = realFetch;
  }
  assert.ok(calls.every((c) => !c.url.includes('/api/sessions')), calls.map((c) => c.url).join(' '));
});

test('a refusal carries the state so the caller can repair', async () => {
  reset({ code: 'ABCDE', seat: 0, token: 'tok', seq: 7, lobby: false });
  const { fn } = fakeFetch([{ status: 409, body: { error: 'stale_seq', seq: 9, state: { turnNo: 2 } } }]);
  const realFetch = globalThis.fetch;
  globalThis.fetch = fn;
  try {
    await assert.rejects(() => play({ type: 'yield' }, 'act-3'), (err) => {
      assert.equal(err.status, 409);
      assert.equal(err.body.seq, 9);
      assert.ok(err.body.state);
      return true;
    });
  } finally {
    globalThis.fetch = realFetch;
  }
});

test('watching drops any seat identity', async () => {
  reset({ code: 'ABCDE', seat: 2, token: 'leftover', lobby: false });
  const { fn } = fakeFetch([{ status: 200, body: { code: 'ABCDE', seat: -1, spectator: true, watchingAs: -1, watchId: 'w1', lobby: false } }]);
  const realFetch = globalThis.fetch;
  globalThis.fetch = fn;
  try {
    await watch('ABCDE');
  } finally {
    globalThis.fetch = realFetch;
  }
  assert.equal(coop.token, '', 'a spectator must not authenticate as a player');
  assert.equal(coop.seat, -1);
  assert.equal(coop.watchId, 'w1');
});

test('backoff doubles and is capped', () => {
  assert.equal(backoffMs(1), 1000);
  assert.equal(backoffMs(2), 2000);
  assert.equal(backoffMs(3), 4000);
  assert.equal(backoffMs(8), 15000);
});

// A manual clock, so scheduler assertions do not depend on wall time.
function fakeTimers() {
  let now = 0;
  let seq = 1;
  const queue = new Map();
  const flush = () => new Promise((resolve) => setImmediate(resolve));
  return {
    setTimeout(fn, ms) {
      const id = seq++;
      queue.set(id, { at: now + ms, fn });
      return id;
    },
    clearTimeout(id) {
      queue.delete(id);
    },
    async advance(ms) {
      const target = now + ms;
      for (;;) {
        let dueKey = 0;
        let due = null;
        for (const [id, entry] of queue) {
          if (entry.at <= target && (!due || entry.at < due.at)) {
            dueKey = id;
            due = entry;
          }
        }
        if (!due) break;
        queue.delete(dueKey);
        now = due.at;
        due.fn();
        await flush();
        await flush();
      }
      now = target;
    },
    get pending() {
      return queue.size;
    },
  };
}

test('the poller schedules the next tick only after the last one settles', async () => {
  const timers = fakeTimers();
  const events = [];
  let ticks = 0;
  const poller = createPoller({
    timers,
    tick: async () => {
      ticks += 1;
    },
    onEvent: (kind) => events.push(kind),
  });
  poller.start(0);
  await timers.advance(0);
  assert.equal(ticks, 1);
  assert.equal(timers.pending, 1, 'exactly one timer waits for the next tick');
  await timers.advance(POLL_INTERVAL);
  assert.equal(ticks, 2);
  poller.stop();
  assert.equal(timers.pending, 0, 'stopping clears the timer');
});

test('three consecutive failures stop the poller as offline', async () => {
  const timers = fakeTimers();
  const events = [];
  const poller = createPoller({
    timers,
    tick: async () => {
      throw Object.assign(new Error('boom'), { status: 503 });
    },
    onEvent: (kind) => events.push(kind),
  });
  poller.start(0);
  await timers.advance(0);
  assert.equal(poller.failures, 1);
  assert.deepEqual(events, ['backoff']);
  await timers.advance(1000);
  assert.equal(poller.failures, 2);
  await timers.advance(2000);
  assert.equal(poller.failures, 3);
  assert.equal(poller.stopped, true);
  assert.equal(events.at(-1), 'offline');
  assert.equal(timers.pending, 0, 'an offline poller makes no more requests');
});

test('a dead seat stops the poller at once', async () => {
  const timers = fakeTimers();
  const events = [];
  const poller = createPoller({
    timers,
    tick: async () => {
      // The credential is named in the body: that is the server-authored signal, and
      // a bare status is not one (T1.2).
      throw Object.assign(new Error('unauthorized'), { status: 401, body: { error: 'seat_required' } });
    },
    onEvent: (kind) => events.push(kind),
  });
  poller.start(0);
  await timers.advance(0);
  assert.equal(poller.stopped, true);
  assert.deepEqual(events, ['stop'], 'a 401 seat_required is terminal, not a backoff');
});

test('a 401 whose body names no credential is retried, not treated as a dead seat', async () => {
  // A proxy in front of the table can answer 401 without the server's JSON. That is
  // weather: the seat is kept and the tick backs off (ADR-018 item 5).
  const timers = fakeTimers();
  const events = [];
  const poller = createPoller({
    timers,
    tick: async () => {
      throw Object.assign(new Error('unauthorized'), { status: 401 });
    },
    onEvent: (kind) => events.push(kind),
  });
  poller.start(0);
  await timers.advance(0);
  assert.equal(poller.stopped, false);
  assert.deepEqual(events, ['backoff']);
});

test('a success clears the failure count and a 429 retry-after is honoured', async () => {
  const timers = fakeTimers();
  let fail = true;
  const poller = createPoller({
    timers,
    tick: async () => {
      if (fail) throw Object.assign(new Error('slow down'), { status: 429, retryAfter: 5000 });
    },
  });
  poller.start(0);
  await timers.advance(0);
  assert.equal(poller.failures, 1);
  fail = false;
  await timers.advance(5000);
  assert.equal(poller.failures, 0, 'a good tick clears the count');
});

// ---- the transport table at the co-op level (T1.2) ------------------------
//
// A seat is cleared by a server-authored signal only (ADR-018 item 5). These drive
// the real stream and the real poll loop, so the module that forgets a seat is the
// module under test — not a hand-set status.

// sseFetch answers the stream with one SSE chunk and then stays open. A refused
// connection carries the server's JSON error body, which is what names the credential.
function sseFetch(body, { status = 200, error = null } = {}) {
  return async () => {
    if (status !== 200) return { status, ok: false, body: null, json: async () => error };
    const encoder = new TextEncoder();
    let sent = false;
    return {
      status: 200,
      ok: true,
      body: {
        getReader: () => ({
          read: async () => {
            if (sent) return new Promise(() => {}); // the stream stays open
            sent = true;
            return { done: false, value: encoder.encode(body) };
          },
        }),
      },
    };
  };
}

const tick = () => new Promise((r) => setTimeout(r, 30));

async function withFetch(fn, run) {
  const real = globalThis.fetch;
  globalThis.fetch = fn;
  try {
    return await run();
  } finally {
    globalThis.fetch = real;
  }
}

test('a failed stream keeps the credential and says reconnecting', async () => {
  await withSeatRecord(async (stored) => {
    await withFetch(async () => { throw new Error('network down'); }, async () => {
      await startStreaming(() => {}, null, { backoff: [500] });
      await tick();
      assert.equal(coop.status, 'reconnecting');
      assert.equal(coop.token, 'tok', 'a dropped connection must not forget the seat');
      assert.equal(coop.seat, 1, 'a dropped connection must not give up the chair');
      assert.deepEqual(stored(), { seat: 1, token: 'tok' }, 'the stored chair survived the drop');
      stopStreaming();
    });
  });
});

test('a stream that answers again clears the reconnecting state by itself', async () => {
  await withSeatRecord(async (stored) => {
    coop.status = 'reconnecting';
    await withFetch(sseFetch('event: state\ndata: {"seq":2,"code":"ABCDE","seat":1,"room":{"code":"ABCDE"}}\n\n'), async () => {
      await startStreaming(() => {}, null, { backoff: [1] });
      await tick();
      assert.equal(coop.status, '', 'the chip must clear when the table answers');
      assert.deepEqual(stored(), { seat: 1, token: 'tok' });
      stopStreaming();
    });
  });
});

test('a seat_removed bye still reaches seat_lost', async () => {
  await withSeatRecord(async (stored) => {
    await withFetch(sseFetch('event: bye\ndata: {"reason":"seat_removed"}\n\n'), async () => {
      await startStreaming(() => {});
      await tick();
      assert.equal(coop.status, 'seat_lost');
      assert.equal(coop.token, '');
      assert.equal(coop.seat, -1);
      assert.equal(stored(), null, 'a real seat verdict forgets the stored chair too');
      stopStreaming();
    });
  });
});

test('a bye reason this build does not know keeps the credential', async () => {
  // A reason a later server adds is not an authorisation decision: it is retried, and
  // the chair stays (ADR-018 item 5). Today's code forgot the seat for it.
  await withSeatRecord(async (stored) => {
    await withFetch(sseFetch('event: bye\ndata: {"reason":"quarantined"}\n\n'), async () => {
      await startStreaming(() => {}, null, { backoff: [500] });
      await tick();
      assert.equal(coop.token, 'tok', 'an unknown bye must not forget the seat');
      assert.equal(coop.seat, 1, 'an unknown bye must not give up the chair');
      assert.equal(coop.status, 'reconnecting');
      assert.deepEqual(stored(), { seat: 1, token: 'tok' });
      stopStreaming();
    });
  });
});

test('a 401 seat_required still reaches seat_lost through the stream', async () => {
  await withSeatRecord(async (stored) => {
    await withFetch(sseFetch('', { status: 401, error: { error: 'seat_required' } }), async () => {
      await startStreaming(() => {});
      await tick();
      assert.equal(coop.status, 'seat_lost');
      assert.equal(coop.token, '');
      assert.equal(stored(), null, 'the credential named in the 401 is gone from storage');
      stopStreaming();
    });
  });
});

test('a cancelled bye clears the room, not the seat', async () => {
  await withSeatRecord(async (stored) => {
    await withFetch(sseFetch('event: bye\ndata: {"reason":"cancelled"}\n\n'), async () => {
      await startStreaming(() => {});
      await tick();
      assert.equal(coop.status, 'room_ended');
      assert.notEqual(coop.status, 'seat_lost', 'a closed room is not a taken chair');
      // The ROOM goes, so the credential is not dropped here: app.js clears it with the
      // room, through clearRoom(ROOM_GONE). Forgetting it on its own was the bug.
      assert.equal(coop.token, 'tok');
      assert.deepEqual(stored(), { seat: 1, token: 'tok' });
      stopStreaming();
    });
  });
});

test('a 404 clears the room, not the seat', async () => {
  await withSeatRecord(async (stored) => {
    await withFetch(sseFetch('', { status: 404, error: { error: 'room not found' } }), async () => {
      await startStreaming(() => {});
      await tick();
      assert.equal(coop.status, 'room_ended');
      assert.equal(coop.token, 'tok');
      assert.deepEqual(stored(), { seat: 1, token: 'tok' });
      stopStreaming();
    });
  });
});

test('a transient poll failure keeps the credential and says reconnecting', async () => {
  await withSeatRecord(async (stored) => {
    const { fn } = fakeFetch([{ status: 503, body: { error: 'busy' } }]);
    await withFetch(fn, async () => {
      const poller = startPolling(() => {}, 5);
      await tick();
      poller.stop();
    });
    assert.equal(coop.status, 'reconnecting');
    assert.equal(coop.token, 'tok', 'a 503 must not forget the seat');
    assert.equal(coop.seat, 1);
    assert.deepEqual(stored(), { seat: 1, token: 'tok' }, 'the stored record survived the 503');
  });
});

test('a bare 403 through the poller keeps the credential', async () => {
  // The pre-fix poller's terminal set was 401/404/410. A WAF or auth proxy answering
  // 403 must not newly cost a seat on this path either.
  await withSeatRecord(async (stored) => {
    const { fn } = fakeFetch([{ status: 403, body: null }]);
    await withFetch(fn, async () => {
      const poller = startPolling(() => {}, 5);
      await tick();
      poller.stop();
    });
    assert.equal(coop.status, 'reconnecting');
    assert.equal(coop.token, 'tok', 'a 403 must not forget the seat');
    assert.equal(coop.seat, 1);
    assert.deepEqual(stored(), { seat: 1, token: 'tok' }, 'the stored record survived the 403');
  });
});

test('a 410 through the poller keeps the credential', async () => {
  // No route in this server emits 410. A CDN answering 410 must not be read as a
  // room verdict that forgets a live chair.
  await withSeatRecord(async (stored) => {
    const { fn } = fakeFetch([{ status: 410, body: null }]);
    await withFetch(fn, async () => {
      const poller = startPolling(() => {}, 5);
      await tick();
      poller.stop();
    });
    assert.equal(coop.status, 'reconnecting');
    assert.equal(coop.token, 'tok', 'a proxy 410 must not forget the seat');
    assert.equal(coop.seat, 1);
    assert.deepEqual(stored(), { seat: 1, token: 'tok' }, 'the stored record survived the 410');
  });
});

test('a 404 with a seat_required body clears the room, not the seat, through the poller', async () => {
  // The status wins over the body: only a 401 may carry a credential verdict.
  await withSeatRecord(async (stored) => {
    const { fn } = fakeFetch([{ status: 404, body: { error: 'seat_required' } }]);
    await withFetch(fn, async () => {
      const poller = startPolling(() => {}, 5);
      await tick();
      poller.stop();
    });
    assert.equal(coop.status, 'room_ended');
    assert.equal(coop.token, 'tok');
    assert.equal(coop.seat, 1);
    assert.deepEqual(stored(), { seat: 1, token: 'tok' });
  });
});

test('a 401 seat_required still reaches seat_lost through the poller', async () => {
  await withSeatRecord(async (stored) => {
    const { fn } = fakeFetch([{ status: 401, body: { error: 'seat_required' } }]);
    await withFetch(fn, async () => {
      const poller = startPolling(() => {}, 5);
      await tick();
      poller.stop();
    });
    assert.equal(coop.status, 'seat_lost');
    assert.equal(coop.token, '');
    assert.equal(coop.seat, -1);
    assert.equal(stored(), null, 'a 401 seat verdict forgets the stored chair too');
  });
});

test('a stale frame from the same room is discarded', () => {
  // A slow poll answer must not put the board back a turn (F-51).
  reset();
  adopt({ code: 'AAAAA', seat: 0, token: 't', seq: 9, state: { turnNo: 9 } });
  coop.seq = 9;
  adopt({ code: 'AAAAA', seat: 0, token: 't', seq: 4, state: { turnNo: 4 } });
  assert.equal(coop.seq, 9, 'a lower sequence must be ignored');
  assert.equal(coop.state.turnNo, 9, 'and must not overwrite the board');

  // The same answer for a newer sequence is applied.
  adopt({ code: 'AAAAA', seat: 0, token: 't', seq: 10, state: { turnNo: 10 } });
  assert.equal(coop.state.turnNo, 10);

  // A deliberate switch to a different room is never stale, even at a lower sequence.
  // (An answer for a different room that is NOT a deliberate switch is dropped whole —
  // see "a late frame from a room the tab left cannot move it back".)
  adopt({ code: 'BBBBB', seat: 0, token: 'u', seq: 1, state: { turnNo: 1 } }, { switchRoom: true });
  assert.equal(coop.code, 'BBBBB');
  assert.equal(coop.seq, 1);
});

// ---- per-tab seat records (T10) -------------------------------------------
//
// Two tabs of one profile used to share the room-scoped record, so the second tab
// adopted (and could overwrite) the first tab's chair. The record is keyed by a
// sessionStorage tab id now; these tests drive the module the way two tabs do.

function fakeStorage(shared) {
  return {
    getItem: (k) => (shared.has(k) ? shared.get(k) : null),
    setItem: (k, v) => shared.set(k, String(v)),
    removeItem: (k) => shared.delete(k),
  };
}

async function withStorage(run) {
  const realLocal = globalThis.localStorage;
  const realSession = globalThis.sessionStorage;
  try {
    return await run();
  } finally {
    globalThis.localStorage = realLocal;
    globalThis.sessionStorage = realSession;
  }
}

// withSeatRecord starts one tab at a table with a real stored seat record and hands
// the test a reader for that record. Checking coop.token alone cannot catch a
// regression that clears localStorage while leaving the in-memory token intact.
async function withSeatRecord(run) {
  const shared = new Map();
  await withStorage(async () => {
    globalThis.localStorage = fakeStorage(shared);
    globalThis.sessionStorage = fakeStorage(new Map([['regicide.tab', 'T1']]));
    reset({ code: 'ABCDE', seat: 1, token: 'tok', lobby: false, room: { code: 'ABCDE' } });
    storeSeat();
    await run(() => JSON.parse(shared.get('regicide.room.ABCDE.T1') || 'null'));
  });
}

test('two tabs of one profile keep their own seat record', async () => {
  await withStorage(() => {
    const shared = new Map();
    const tabA = new Map([['regicide.tab', 'A']]);
    const tabB = new Map([['regicide.tab', 'B']]);
    globalThis.localStorage = fakeStorage(shared);

    // Tab A hosts.
    globalThis.sessionStorage = fakeStorage(tabA);
    reset({ code: 'ABCDE', seat: 0, token: 'tokenA' });
    storeSeat();

    // Tab B opens the same room link: it must not inherit A's chair.
    globalThis.sessionStorage = fakeStorage(tabB);
    reset({ code: 'ABCDE', seat: -1, token: '' });
    assert.equal(loadSeat('ABCDE'), false, 'the second tab adopted the first tab seat');
    reset({ code: 'ABCDE', seat: 1, token: 'tokenB' });
    storeSeat();

    // A reload in each tab still finds that tab's own chair.
    globalThis.sessionStorage = fakeStorage(tabA);
    reset({ code: 'ABCDE', seat: -1, token: '' });
    assert.equal(loadSeat('ABCDE'), true, 'tab A lost its own chair');
    assert.equal(coop.seat, 0);
    assert.equal(coop.token, 'tokenA', 'tab B overwrote tab A seat');

    globalThis.sessionStorage = fakeStorage(tabB);
    reset({ code: 'ABCDE', seat: -1, token: '' });
    assert.equal(loadSeat('ABCDE'), true, 'tab B lost its chair');
    assert.equal(coop.seat, 1);
    assert.equal(coop.token, 'tokenB');

    // Forgetting one tab's chair leaves the other tab's record alone.
    forgetSeat('ABCDE');
    globalThis.sessionStorage = fakeStorage(tabA);
    reset({ code: 'ABCDE', seat: -1, token: '' });
    assert.equal(loadSeat('ABCDE'), true, 'closing tab B forgot tab A seat');
  });
});

test('a covering record belongs to the tab that covered', async () => {
  await withStorage(() => {
    const shared = new Map();
    const tabA = new Map([['regicide.tab', 'A']]);
    const tabB = new Map([['regicide.tab', 'B']]);
    globalThis.localStorage = fakeStorage(shared);
    shared.set('regicide.room.ABCDE.return.A', JSON.stringify({ seat: 0, token: 'ownA' }));

    globalThis.sessionStorage = fakeStorage(tabB);
    reset({ code: 'ABCDE', seat: 1, token: 'covering' });
    assert.equal(returnSeat(), null, 'tab B inherited tab A covering record');

    globalThis.sessionStorage = fakeStorage(tabA);
    reset({ code: 'ABCDE', seat: 2, token: 'covering' });
    assert.deepEqual(returnSeat(), { seat: 0, token: 'ownA' });
  });
});

test('the pre-T10 room record is adopted once', async () => {
  await withStorage(() => {
    const shared = new Map();
    const tabA = new Map([['regicide.tab', 'A']]);
    const tabB = new Map([['regicide.tab', 'B']]);
    globalThis.localStorage = fakeStorage(shared);
    shared.set('regicide.room.ABCDE', JSON.stringify({ seat: 0, token: 'legacy' }));

    globalThis.sessionStorage = fakeStorage(tabA);
    reset({ code: 'ABCDE', seat: -1, token: '' });
    assert.equal(loadSeat('ABCDE'), true, 'the upgrade lost the existing chair');
    assert.equal(coop.token, 'legacy');
    assert.equal(shared.has('regicide.room.ABCDE'), false, 'the legacy record was left for a second tab');

    globalThis.sessionStorage = fakeStorage(tabB);
    reset({ code: 'ABCDE', seat: -1, token: '' });
    assert.equal(loadSeat('ABCDE'), false, 'a second tab adopted the migrated chair');
  });
});

test('a covering tab that loses its covering seat can still return to its own', async () => {
  // applyOutcome(SEAT_LOST) used forgetSeat, which drops the RETURN record too. A tab
  // covering another chair was then offered a free chair while its own chair stayed
  // held by a token no browser kept. The rejected chair goes; the one this tab still
  // owns survives.
  await withStorage(() => {
    const shared = new Map();
    globalThis.localStorage = fakeStorage(shared);
    globalThis.sessionStorage = fakeStorage(new Map([['regicide.tab', 'T1']]));
    reset({ code: 'ABCDE', seat: 2, token: 'covering', lobby: false, room: { code: 'ABCDE' } });
    storeSeat();
    shared.set('regicide.room.ABCDE.return.T1', JSON.stringify({ seat: 0, token: 'own' }));

    applyOutcome(SEAT_LOST);

    assert.equal(coop.status, 'seat_lost');
    assert.equal(coop.token, '');
    assert.equal(coop.seat, -1);
    assert.equal(shared.has('regicide.room.ABCDE.T1'), false, 'the rejected chair is forgotten');
    assert.deepEqual(returnSeat(), { seat: 0, token: 'own' }, 'the chair this tab still owns is kept');
  });
});

// The return-to-own-seat path obeys the same transport table (T1.2d): its read is one
// more transport event, not a special case. A bare 401 is weather and must not spend the
// record for the chair this tab still owns; a 401 whose body names the credential is the
// server's verdict and drops it.
test('returnToOwnSeat spends the return record only for a server-authored seat loss', async () => {
  await withStorage(async () => {
    const shared = new Map();
    globalThis.localStorage = fakeStorage(shared);
    globalThis.sessionStorage = fakeStorage(new Map([['regicide.tab', 'T1']]));
    const returnKey = 'regicide.room.ABCDE.return.T1';
    const cover = () => {
      reset({ code: 'ABCDE', seat: 2, token: 'covering', lobby: false, room: { code: 'ABCDE' } });
      shared.set(returnKey, JSON.stringify({ seat: 0, token: 'own' }));
    };
    // A refusal shaped like call() sees it: the JSON body is where the credential is named.
    const refusal = (status, body) => async () => ({
      ok: false,
      status,
      headers: { get: () => null },
      json: async () => body,
    });

    cover();
    await withFetch(refusal(401, null), async () => {
      await assert.rejects(returnToOwnSeat());
    });
    assert.deepEqual(returnSeat(), { seat: 0, token: 'own' }, 'a credential-less 401 cleared the return record');

    cover();
    await withFetch(refusal(401, { error: 'seat_required' }), async () => {
      await assert.rejects(returnToOwnSeat());
    });
    assert.equal(returnSeat(), null, 'a 401 naming the seat did not spend the dead return record');
  });
});

// C1.3: a frame or an answer that names a room the tab is no longer at must not win.
// The seat-lifecycle smoke reproduced this one run in fifty: leave a table, create
// another, and a poll or stream frame still in flight for the old table was adopted as
// if the tab had joined it, because adopt() treated any different room code as a
// deliberate switch. The tab then held the new room's token while posting to the old
// room, which the server refuses with "Take a seat first".
test('a late frame from a room the tab left cannot move it back', () => {
  reset();
  adopt({ code: 'AAAAA', seat: 0, token: 'ta', seq: 3, room: { code: 'AAAAA' } });
  assert.equal(coop.code, 'AAAAA');

  // Creating or joining another table is the deliberate switch, and it is the only
  // thing allowed to change the room.
  adopt({ code: 'BBBBB', seat: 0, token: 'tb', seq: 0, room: { code: 'BBBBB' } }, { switchRoom: true });
  assert.equal(coop.code, 'BBBBB', 'the deliberate switch did not take');

  // The old table's stream was still open. Its frame must be dropped whole: adopting
  // the code would be enough to send the next action to the wrong room.
  adopt({ code: 'AAAAA', seat: -1, seq: 9 });
  assert.equal(coop.code, 'BBBBB', 'a stale frame moved the tab back to the old room');
  assert.equal(coop.seat, 0, 'a stale frame changed the seat');
  assert.equal(coop.token, 'tb', 'a stale frame changed the credential');

  // An empty tab is the one case that may be established by an answer: adopt() is the
  // module's only door, and the first answer is what tells it which table it is at.
  reset();
  adopt({ code: 'CCCCC', seat: -1, seq: 7 });
  assert.equal(coop.code, 'CCCCC', 'the first answer must still seat an empty tab');
  assert.equal(coop.seq, 7, 'and its sequence comes with it');
  assert.equal(coop.seat, -1, 'and a seatless answer leaves the tab seatless');
});

// The stream path builds its own frame object, so it must forward the frame's room
// code or the guard above never sees it. The recheck found exactly that: the server
// sent the code and adoptFrame dropped it, which made the fix inert on the one path a
// closing stream uses.
test('a stream frame forwards its room code, so a stale one is refused', () => {
  reset();
  adopt({ code: 'AAAAA', seat: 0, token: 'ta', seq: 3 });
  adopt({ code: 'BBBBB', seat: 0, token: 'tb', seq: 0 }, { switchRoom: true });
  const before = { seq: coop.seq, state: coop.state };
  adoptFrame({ code: 'AAAAA', seq: 9, seat: 0, room: { code: 'AAAAA' }, lobby: false, state: { turnNo: 9 } });
  assert.equal(coop.code, 'BBBBB', 'a stream frame from the old table moved the tab');
  assert.equal(coop.seq, before.seq, 'and it must not move the sequence');
  assert.equal(coop.state, before.state, 'and it must not replace the board');

  // The current table's frame is still applied, code and all.
  adoptFrame({ code: 'BBBBB', seq: 4, seat: 0, room: { code: 'BBBBB' }, lobby: false, state: { turnNo: 4 } });
  assert.equal(coop.seq, 4);
  assert.equal(coop.state.turnNo, 4);
});
