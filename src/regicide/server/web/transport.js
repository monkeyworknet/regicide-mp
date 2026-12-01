// transport.js — what a transport event means for a seat (ADR-018 / D-102, T1.2).
//
// A dropped connection is not an authorisation decision. The server authors exactly
// two verdicts on a seat — the `seat_removed` bye, and a 401 whose body says
// `seat_required` / `watch_required` (or the stream's `seat_or_watch_required`) — and
// one on the room — the `cancelled`, `closed` and `expired` byes. Everything else is
// weather: a watchdog expiry, a 429, a 503, an EOF, a network error. A transport event
// must keep the credential and be retried, or the operator loses a seat to a blip.
//
// This table lives in one place, and it is pure: live.js decides whether to stop or
// reconnect, coop.js decides whether to forget a seat or the room, and app.js picks
// the screen. Unknown values are TRANSIENT on purpose — a reason string added by a
// later server must never cost a player their chair.

// SEAT_LOST clears the stored credential. ROOM_GONE clears the room and returns to
// the menu. TRANSIENT keeps both and retries.
export const SEAT_LOST = 'seat_lost';
export const ROOM_GONE = 'room_gone';
export const TRANSIENT = 'transient';

// The byes that end a seat and a room. A bye is the server's own sentence, so it wins
// over the absence of a status code.
const SEAT_LOST_REASONS = new Set(['seat_removed']);
const ROOM_GONE_REASONS = new Set(['cancelled', 'closed', 'expired']);

// The error codes a 401 carries when the credential is the thing that failed. A 401
// with any other body is not a verdict this build understands: it is retried.
const SEAT_LOST_ERRORS = new Set(['seat_required', 'watch_required', 'seat_or_watch_required']);

// classifyTransport grades one transport event: { status, error, reason }. `status`
// is the HTTP status of a refused request, `error` the `error` field of its JSON body,
// `reason` the `reason` of a bye frame. Any field may be absent.
export function classifyTransport(event = {}) {
  const { status = 0, error = '', reason = '' } = event || {};
  const bye = String(reason || '').trim().toLowerCase();
  if (bye) {
    if (SEAT_LOST_REASONS.has(bye)) return SEAT_LOST;
    if (ROOM_GONE_REASONS.has(bye)) return ROOM_GONE;
    // reconnect, shutdown, and any reason a later server adds: come back.
    return TRANSIENT;
  }
  const code = Number(status);
  const failure = String(error || '').trim().toLowerCase();
  // The status decides which verdict a body may carry. A body naming a credential is
  // only evidence when the server actually answered 401: the same words in a 404, a
  // 429 or a 5xx are a proxy's text, not a decision about this player's chair.
  if (code === 401 && SEAT_LOST_ERRORS.has(failure)) return SEAT_LOST;
  // A 404 is the only HTTP room verdict in ADR-018. No server here emits a 410, so a
  // proxy's 410 is weather: it must not clear a live player's credential.
  if (code === 404) return ROOM_GONE;
  // A bare 403 is not in ADR-018's seat-loss vocabulary. An auth proxy or a WAF can
  // answer 403 without ever considering the chair, so it is weather like any other
  // status this build does not authorise.
  return TRANSIENT;
}
