// The transport table (T1.2): one event in, exactly one outcome out. These are the
// cases the operator's seat depended on, plus the unknown values that must never cost
// a chair: a reason this build has never heard of is TRANSIENT, not terminal.
// This table CHARACTERISES the switch in transport.js; it does not independently prove
// that live.js, coop.js and app.js consume the verdict. The stream and poller tests,
// and the browser smokes, cover those consumers separately.
import test from 'node:test';
import assert from 'node:assert/strict';

import {
  classifyTransport, SEAT_LOST, ROOM_GONE, TRANSIENT,
} from '../../regicide/server/web/transport.js';

const CASES = [
  // A server-authored verdict on this seat: clear the credential.
  { what: 'the seat_removed bye', event: { reason: 'seat_removed' }, want: SEAT_LOST },
  { what: 'a 401 whose body says seat_required', event: { status: 401, error: 'seat_required' }, want: SEAT_LOST },
  { what: 'a 401 whose body says watch_required', event: { status: 401, error: 'watch_required' }, want: SEAT_LOST },
  { what: 'a 401 whose body says seat_or_watch_required (the stream route)', event: { status: 401, error: 'seat_or_watch_required' }, want: SEAT_LOST },
  { what: 'a bare 403 (a proxy, not a seat verdict)', event: { status: 403 }, want: TRANSIENT },
  { what: 'a 403 whose body names a credential (still not a 401)', event: { status: 403, error: 'seat_required' }, want: TRANSIENT },

  // A server-authored verdict on the room: clear the room, back to the menu.
  { what: 'the cancelled bye', event: { reason: 'cancelled' }, want: ROOM_GONE },
  { what: 'the closed bye', event: { reason: 'closed' }, want: ROOM_GONE },
  { what: 'the expired bye', event: { reason: 'expired' }, want: ROOM_GONE },
  { what: 'a 404 (no such room)', event: { status: 404 }, want: ROOM_GONE },
  { what: 'a 404 with a seat_required body (the status wins)', event: { status: 404, error: 'seat_required' }, want: ROOM_GONE },
  { what: 'a 410 (a proxy, not a room verdict this build authors)', event: { status: 410 }, want: TRANSIENT },

  // Transport events: keep the token, show reconnecting, retry.
  { what: 'the reconnect bye (the ten-minute rollover)', event: { reason: 'reconnect' }, want: TRANSIENT },
  { what: 'the shutdown bye', event: { reason: 'shutdown' }, want: TRANSIENT },
  { what: 'a watchdog expiry (no status, no reason)', event: {}, want: TRANSIENT },
  { what: 'a 429', event: { status: 429 }, want: TRANSIENT },
  { what: 'a 429 with a seat_required body (the status wins)', event: { status: 429, error: 'seat_required' }, want: TRANSIENT },
  { what: 'a 500', event: { status: 500 }, want: TRANSIENT },
  { what: 'a 500 with a seat_required body (the status wins)', event: { status: 500, error: 'seat_required' }, want: TRANSIENT },
  { what: 'a 502', event: { status: 502 }, want: TRANSIENT },
  { what: 'a 503', event: { status: 503 }, want: TRANSIENT },
  { what: 'a 401 with no body at all', event: { status: 401 }, want: TRANSIENT },
  { what: 'a 401 with a body this build does not know', event: { status: 401, error: 'session_rotated' }, want: TRANSIENT },
  { what: 'a bye reason this build does not know', event: { reason: 'quarantined' }, want: TRANSIENT },
  { what: 'a status this build does not know', event: { status: 418 }, want: TRANSIENT },
  { what: 'a network error', event: { error: 'Failed to fetch' }, want: TRANSIENT },
];

for (const c of CASES) {
  test(`classifyTransport: ${c.what} is ${c.want}`, () => {
    assert.equal(classifyTransport(c.event), c.want);
  });
}

test('classifyTransport accepts no argument at all, and still keeps the seat', () => {
  assert.equal(classifyTransport(), TRANSIENT);
  assert.equal(classifyTransport(undefined), TRANSIENT);
  assert.equal(classifyTransport(null), TRANSIENT);
});

test('classifyTransport trims and lowercases what the server sent', () => {
  assert.equal(classifyTransport({ reason: ' Seat_Removed ' }), SEAT_LOST);
  assert.equal(classifyTransport({ status: '404' }), ROOM_GONE);
  assert.equal(classifyTransport({ status: 401, error: 'Seat_Required' }), SEAT_LOST);
});

test('the three outcomes are distinct', () => {
  assert.equal(new Set([SEAT_LOST, ROOM_GONE, TRANSIENT]).size, 3);
});
