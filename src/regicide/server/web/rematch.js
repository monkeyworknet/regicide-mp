// The rematch lobby as data (ADR-018 / D-102).
//
// When the host presses *Play again* the server keeps the seats, the tokens, the names,
// `Ready` and the finished game, sets `room.rematch`, and deals only on `Start`. That
// state had no screen: the host's sheet closed and every other seat kept a full-screen
// end sheet over a lobby it was never shown. This module decides what the lobby says and
// which controls exist, so coop.js only draws it and app.js only wires it — the same
// split endsheet.js uses.
//
// Pure: no DOM, no globals, so a reload that lands straight in the lobby can be tested
// from a room payload with no browser. Every word it returns is read from the catalogue
// when the model is built, so a locale switch reaches the next paint.

import { t } from './i18n.js';

// The controls the renderer knows how to wire. A rematch lobby carries no seat action:
// the chairs are fixed and a join takes a freed one, and the real client has no ready
// control — so nothing here would do anything but refuse.
export const REMATCH_ACTIONS = ['start', 'log'];
// The ids inside the "Log & replay" disclosure, shared with the end sheet.
export const REMATCH_LOG_ACTIONS = ['history', 'copyLog', 'downloadLog', 'watchReplay'];

// inRematchLobby is the one test for the state. `rematch` true with `lobby` false is the
// server's spelling of "finished game, seats kept, waiting for Start" (T1.3), and asking
// both questions is what keeps a room that has never dealt out of this screen.
export function inRematchLobby(room) {
  return Boolean(room && room.rematch && !room.lobby && !room.cancelled);
}

// rematchLobbyModel builds the screen. Options:
//   isHost   the crown is on this tab's seat
//   watching this tab is a spectator: no seat, no hand, no control that acts
//   result   the finished game's outcome, {won}, or null when the tab has no state yet
export function rematchLobbyModel(room, opts = {}) {
  const r = room || {};
  const isHost = Boolean(opts.isHost);
  const watching = Boolean(opts.watching);
  const model = {
    code: r.code || '',
    title: t('lobby.rematch_title'),
    lede: t('lobby.rematch_lede'),
    lines: [],
    seats: [],
    start: null,
    waiting: '',
    log: null,
  };

  // The result and the log are the reason the server does not rotate the replay on
  // /again (D-102 item 3), so the lobby carries both rather than leaving a player who
  // reloaded with no way back to the game they just played.
  if (opts.result) {
    model.lines.push({ text: opts.result.won ? t('lobby.rematch_won') : t('lobby.rematch_lost') });
  }
  model.lines.push({ text: t('lobby.rematch_log_stays') });

  const hostSeat = Number.isInteger(r.hostSeat) ? r.hostSeat : -1;
  model.seats = (Array.isArray(r.seats) ? r.seats : []).map((seat) => ({
    seat: seat.seat,
    name: seat.name || t('end.seat_label', { n: seat.seat + 1 }),
    crown: seat.seat === hostSeat,
    you: Boolean(seat.you),
    bot: Boolean(seat.bot),
    away: Boolean(seat.away),
    left: Boolean(seat.left),
  }));

  // History and Copy log are local text read from the finished board, so every seat has
  // them. Download the log and Watch the replay call room routes only the host may use
  // (D-47; room_api.go:588-599 and :602-618 answer 403 not_host to anyone else), so they
  // are built for the host alone. That refusal is the server's decision, not a client
  // bug to paper over with a button whose only answer is an error.
  const log = [{ id: 'history', label: t('end.history') }, { id: 'copyLog', label: t('end.copy_log') }];
  if (isHost) {
    log.push({ id: 'downloadLog', label: t('end.download_log') });
    log.push({ id: 'watchReplay', label: t('end.watch_replay') });
  }
  model.log = { label: t('end.log_and_replay'), children: log };

  if (isHost) {
    const players = Number(r.players) || model.seats.length;
    const enabled = Boolean(r.startable);
    model.start = {
      label: t('coop.start_game'),
      enabled,
      // A disabled button with no reason reads as a broken one; these are the only two
      // reasons the server has for not offering a deal (room_api.go, Startable).
      note: enabled ? '' : (players < 2
        ? t('lobby.rematch_needs_seat')
        : t('lobby.waiting_every_seat')),
    };
  } else {
    // A guest is told what they are waiting for instead of being offered a control that
    // would refuse them, and a spectator is not told to wait for a seat they do not hold.
    model.waiting = watching
      ? t('lobby.rematch_watching')
      : t('lobby.rematch_waiting_host');
  }
  return model;
}
