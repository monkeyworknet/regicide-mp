// Unit tests for the rematch lobby's data model (ADR-018 / D-102). The screen exists
// because the server keeps a room in a state after a finished game instead of dealing
// straight away; the tests pin who is offered what, so a Start button cannot reappear
// for a guest and a reload can be judged from a room payload with no browser.
import test from 'node:test';
import assert from 'node:assert/strict';

import {
  inRematchLobby, rematchLobbyModel, REMATCH_ACTIONS, REMATCH_LOG_ACTIONS,
} from '../../regicide/server/web/rematch.js';

const ids = (model) => model.log.children.map((c) => c.id);

// The shape the server publishes for a two-seat room after Play again: `rematch` true,
// `lobby` false, the seats kept with their names and the crown re-elected onto seat 0.
function rematchRoom(extra = {}) {
  return Object.assign({
    code: '7KQ2',
    hostSeat: 0,
    capacity: 4,
    players: 2,
    lobby: false,
    rematch: true,
    startable: true,
    seats: [
      { seat: 0, name: 'Ada', ready: true, you: true, away: false },
      { seat: 1, name: 'Bo', ready: true, you: false, away: false },
    ],
  }, extra);
}

test('the rematch state is rematch-without-lobby, and nothing else is', () => {
  assert.equal(inRematchLobby(rematchRoom()), true);
  // A room that has never dealt: Lobby, not Rematch.
  assert.equal(inRematchLobby(rematchRoom({ rematch: false, lobby: true })), false);
  // A dealt, live table.
  assert.equal(inRematchLobby(rematchRoom({ rematch: false })), false);
  // A closed table is the menu's business, not a lobby's.
  assert.equal(inRematchLobby(rematchRoom({ cancelled: true })), false);
  assert.equal(inRematchLobby(null), false);
});

test('a host gets Start, the seats with the crown, and the whole log group', () => {
  const model = rematchLobbyModel(rematchRoom(), { isHost: true, result: { won: false } });
  assert.equal(model.code, '7KQ2');
  assert.equal(model.start.label, 'Start the game');
  assert.equal(model.start.enabled, true);
  assert.equal(model.start.note, '');
  assert.equal(model.waiting, '');
  assert.deepEqual(model.seats.map((s) => s.name), ['Ada', 'Bo']);
  assert.deepEqual(model.seats.map((s) => s.crown), [true, false]);
  assert.deepEqual(model.seats.map((s) => s.you), [true, false]);
  assert.match(model.lines.map((l) => l.text).join(' '), /The last game was a loss\./);
  // D-47: the log download and the replay viewer are the host's.
  assert.deepEqual(ids(model), ['history', 'copyLog', 'downloadLog', 'watchReplay']);
  assert.deepEqual(ids(model).filter((id) => !REMATCH_LOG_ACTIONS.includes(id)), []);
});

test('a guest waits, is offered no deal, and gets the log text but not the file', () => {
  const model = rematchLobbyModel(rematchRoom(), { isHost: false, result: { won: true } });
  assert.equal(model.start, null);
  assert.equal(model.waiting, 'Waiting for the host to start a new game.');
  assert.match(model.lines[0].text, /The last game was a win\./);
  assert.deepEqual(ids(model), ['history', 'copyLog']);
});

test('a spectator is told it is watching and is offered nothing that acts', () => {
  // The server sends `you: false` on every row to a watcher; the model repeats it rather
  // than claiming a seat, so no row of a spectator's lobby is theirs.
  const model = rematchLobbyModel(rematchRoom({
    seats: [
      { seat: 0, name: 'Ada', ready: true, you: false, away: false },
      { seat: 1, name: 'Bo', ready: true, you: false, away: false },
    ],
  }), { isHost: false, watching: true });
  assert.equal(model.start, null);
  assert.equal(model.waiting, 'Watching. The host can deal a new game.');
  assert.deepEqual(ids(model), ['history', 'copyLog']);
  assert.deepEqual(model.seats.filter((s) => s.you), []);
});

test('a reload into the lobby is the same screen, with no state to read first', () => {
  // The payload a reloaded tab has when its first answer is the room (no result line:
  // the tab has not been given a state yet), and the one it has a frame later.
  const cold = rematchLobbyModel(rematchRoom(), { isHost: false });
  const warm = rematchLobbyModel(rematchRoom(), { isHost: false, result: { won: false } });
  assert.deepEqual(cold.seats, warm.seats);
  assert.equal(cold.waiting, warm.waiting);
  assert.equal(cold.code, '7KQ2');
  assert.equal(cold.lines.length, warm.lines.length - 1);
});

test('a lone seat is told why the deal is not offered, not given a dead button', () => {
  const model = rematchLobbyModel(rematchRoom({
    players: 1,
    startable: false,
    seats: [{ seat: 0, name: 'Ada', ready: true, you: true, away: false }],
  }), { isHost: true });
  assert.equal(model.start.enabled, false);
  assert.match(model.start.note, /second seat/);

  const unready = rematchLobbyModel(rematchRoom({ startable: false }), { isHost: true });
  assert.equal(unready.start.enabled, false);
  assert.match(unready.start.note, /ready/);
});

test('every control the model can carry is one the renderer knows', () => {
  const model = rematchLobbyModel(rematchRoom(), { isHost: true });
  const top = model.start ? ['start'] : [];
  assert.deepEqual([...top, 'log'], REMATCH_ACTIONS);
  for (const id of ids(model)) assert.ok(REMATCH_LOG_ACTIONS.includes(id), id);
});
