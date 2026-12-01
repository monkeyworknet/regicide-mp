// live.js — the client half of the presence stream (D-34, D-49).
//
// One `text/event-stream` per tab carries state and presence; actions go
// up as POSTs. This is deliberately a `fetch` reader and not `EventSource`:
// EventSource cannot set request headers, and the seat token travels in
// `X-Regicide-Seat`. Putting a credential in the query string to suit the browser API
// would leak it into logs and referrers, so the parser is 40 lines instead (D-49).
//
// The contract with the caller is small:
//   onState(frame)        a state frame; frame.seq is the table's sequence
//   onPresence(frame)     a presence frame; never a render, never app.state
//   onStatus(status, info)
//        'live'          a connection is open and has sent its headers
//        'reconnecting'  the transport failed; the credential is kept and retried
//        'offline'       the retry cap was spent; the credential is still kept
//        'ended'         a server-authored verdict; info.outcome says which one
//   repair()              called when a frame skips ahead, so the caller can resync
//
// Which failure is which is decided by transport.js, never here: a transport event
// is not an authorisation decision (ADR-018 / D-102, T1.2).
import { classifyTransport, TRANSIENT } from './transport.js';

const BACKOFF = [1000, 2000, 4000, 8000, 15000];
// How many consecutive attempts a failing connection gets before the chip is allowed
// to say the table stopped answering. Bounded on purpose: a screen that retries for
// ever is a screen that never tells the player, and the seat is kept either way.
const MAX_RETRIES = 6;

// parseFrames turns a byte stream into complete SSE events. It is incremental: one
// network chunk can hold half a frame, and a frame can span chunks.
// maxFrameBuffer bounds one frame. A server that never sends the blank line would
// otherwise grow this string for as long as the tab is open (F-51); a frame that big is
// not a state frame, so the buffer is dropped instead of kept.
const maxFrameBuffer = 1 << 20;

export function createFrameParser(onEvent) {
  let buffer = '';
  return (chunk) => {
    buffer += chunk;
    if (buffer.length > maxFrameBuffer) buffer = '';
    for (;;) {
      const cut = buffer.indexOf('\n\n');
      if (cut < 0) break;
      const raw = buffer.slice(0, cut);
      buffer = buffer.slice(cut + 2);
      let id = '';
      let event = 'message';
      const data = [];
      for (const line of raw.split('\n')) {
        if (line.startsWith(':')) continue; // a comment: the ping
        if (line.startsWith('id: ')) id = line.slice(4);
        else if (line.startsWith('event: ')) event = line.slice(7);
        else if (line.startsWith('data: ')) data.push(line.slice(6));
      }
      if (!data.length) continue;
      let payload = null;
      try {
        payload = JSON.parse(data.join('\n'));
      } catch {
        continue; // a truncated frame is dropped, never half-applied
      }
      onEvent({ id, event, data: payload });
    }
  };
}

// responseError reads the server's JSON `error` code off a refused connection. The
// credential itself is only named in that body (room_api.go writes seat_required /
// watch_required, stream.go writes seat_or_watch_required); without it a 401 from a
// proxy is indistinguishable from a dead seat, so it is read as weather.
async function responseError(res) {
  try {
    const body = await res.json();
    return body && typeof body.error === 'string' ? body.error : '';
  } catch {
    return '';
  }
}

// createLive keeps one stream open for as long as the tab is on the table.
export function createLive({
  url,
  headers = () => ({}),
  onState,
  onPresence,
  onStatus,
  repair,
  fetchImpl = null,
  signal = null,
  backoff = BACKOFF,
  maxRetries = MAX_RETRIES,
  // idleMs is how long a stream may be silent before it is declared offline. The
  // server sends a presence heartbeat every 60 ms, so silence is a dead stream, not a
  // quiet table. Without this a network drop froze the board with no chip: the fetch
  // reader can hang for minutes before it rejects (campaign B13).
  idleMs = 12000,
}) {
  const doFetch = fetchImpl || ((u, init) => fetch(u, init));
  let controller = null;
  let stopped = false;
  let attempt = 0;
  let timer = 0;
  let lastSeq = 0;
  let watchdog = 0;
  let softClosePending = false;

  const status = (s, info) => onStatus && onStatus(s, info);

  function clearWatchdog() {
    if (watchdog) clearTimeout(watchdog);
    watchdog = 0;
  }

  // clearTimer drops the pending connection timer. A dropped stream must not leave
  // one connect queued at 250 ms while the retry ladder queues another.
  function clearTimer() {
    if (timer) clearTimeout(timer);
    timer = 0;
  }

  // armWatchdog restarts the silence timer. Every parsed frame (state, presence or
  // bye) is a sign of life; a stream that has sent nothing for idleMs is dead.
  function armWatchdog() {
    if (stopped) return;
    clearWatchdog();
    watchdog = setTimeout(() => {
      watchdog = 0;
      if (stopped) return;
      // Silence is weather, not a verdict: keep the seat and try again.
      status('reconnecting');
      try {
        controller.abort();
      } catch {
        /* already gone */
      }
      schedule();
    }, idleMs);
    // Node's test runner keeps the process alive for a pending timer; the browser has
    // no unref. A live stream that is never stopped must not hold a test for 12 s.
    if (watchdog && typeof watchdog.unref === 'function') watchdog.unref();
  }

  // softClose ends this connection without ending the seat: the reader is released,
  // no bye is reported as terminal, and the loop reconnects at once with the same
  // headers, so lastSeq, the backoff and the caller's state all survive.
  function softClose() {
    if (stopped) return;
    softClosePending = true;
    clearWatchdog();
    clearTimer();
    attempt = 0;
    try {
      controller.abort();
    } catch {
      /* already gone */
    }
    timer = setTimeout(connect, 250);
  }

  // reconnectLater releases a dead connection and retries on the backoff ladder. It is
  // the non-terminal answer to a bye: the seat, the token and the board are kept.
  function reconnectLater() {
    if (stopped) return;
    clearWatchdog();
    try {
      controller.abort();
    } catch {
      /* already gone */
    }
    schedule();
  }

  function schedule() {
    if (stopped) return;
    // One timer by construction. A live stream arms the silence watchdog, and a
    // failure while that watchdog is still pending used to leave its timer behind:
    // the watchdog then fired into this queue, overwrote the id, and two connect()
    // calls shared one controller — the stale one could not be stopped when the tab
    // left. Clearing first makes every path replace the retry, never add to it.
    clearTimer();
    // The watchdog belongs to the connection that just ended, and silence only means
    // something while a stream is meant to be live: left armed, it fired into the
    // waiting retry, cleared that rung and queued another, so `attempt` was spent on
    // a monitoring timer while the real reconnect was pushed a rung further out
    // (T1.2c P2-1). A no-op when the watchdog itself called this.
    clearWatchdog();
    if (attempt >= maxRetries) {
      stopped = true;
      status('offline', { exhausted: true });
      return;
    }
    const wait = backoff[Math.min(attempt, backoff.length - 1)];
    attempt += 1;
    timer = setTimeout(connect, wait);
  }

  async function connect() {
    if (stopped) return;
    softClosePending = false;
    controller = new AbortController();
    const onAbort = () => controller.abort();
    if (signal) {
      if (signal.aborted) return stop();
      signal.addEventListener('abort', onAbort, { once: true });
    }
    try {
      const res = await doFetch(url, {
        method: 'GET',
        headers: { Accept: 'text/event-stream', ...headers() },
        signal: controller.signal,
        cache: 'no-store',
      });
      if (!res.ok || !res.body) {
        // A refused connection is graded, never assumed: a 401 body naming the
        // credential that failed, or a 404, is a server verdict. Every other status —
        // 403, 429, 5xx, an unlabelled 401 — is weather.
        const error = res.ok ? '' : await responseError(res);
        const outcome = classifyTransport({ status: res.status, error });
        if (outcome !== TRANSIENT) {
          stopped = true;
          status('ended', { outcome, status: res.status, error });
          return;
        }
        status('reconnecting', { status: res.status, error });
        schedule();
        return;
      }
      status('live');
      armWatchdog();
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      const feed = createFrameParser(({ id, event, data }) => {
        armWatchdog();
        // Headers alone do not prove the table answered: an empty 200 stream that
        // closes is a failed attempt. Only a state or presence frame clears the ladder.
        if (event !== 'bye') attempt = 0;
        if (event === 'state') {
          const seq = Number(data.seq) || 0;
          // A jump means frames were missed: ask for a snapshot rather than apply a
          // state that skipped an action.
          if (seq > lastSeq + 1 && lastSeq > 0 && repair) repair();
          lastSeq = seq;
          onState && onState(data);
        } else if (event === 'presence') {
          onPresence && onPresence(data);
        } else if (event === 'bye') {
          const reason = (data && data.reason) || '';
          const outcome = classifyTransport({ reason });
          if (outcome === TRANSIENT) {
            // The server ends every stream after ten minutes and expects the client to
            // come straight back ("reconnect"); a shutdown, or a reason a later server
            // adds, is the same class of news. Treating any of them as terminal forgot
            // the seat, wiped its token and froze the board while the table played on:
            // a twelve-royal game could never be finished.
            status('reconnecting', { reason });
            if (reason === 'reconnect') softClose();
            else reconnectLater();
            return;
          }
          stopped = true;
          status('ended', { outcome, reason });
        }
      });
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        feed(decoder.decode(value, { stream: true }));
      }
      // A connection that ended without a bye is a dropped connection, not a verdict.
      // It goes through the same capped ladder as any other transient failure: a proxy
      // accepting and closing streams without a bye used to retry at 4 Hz for ever,
      // never reporting offline. The explicit 'reconnect' bye already queued its
      // immediate, uncapped soft close; do not cancel that timer here.
      if (!stopped && !softClosePending) {
        status('reconnecting');
        clearTimer();
        schedule();
      }
    } catch (err) {
      if (stopped || (err && err.name === 'AbortError')) return;
      status('reconnecting');
      schedule();
    }
  }

  function stop() {
    stopped = true;
    clearWatchdog();
    clearTimer();
    if (controller) controller.abort();
  }

  return {
    start() {
      // A second start() used to run a second reader on the same callbacks.
      clearTimer();
      if (controller) {
        try {
          controller.abort();
        } catch {
          /* already gone */
        }
      }
      timer = 0;
      stopped = false;
      attempt = 0;
      connect();
      return this;
    },
    stop,
    get lastSeq() {
      return lastSeq;
    },
    get stopped() {
      return stopped;
    },
  };
}
