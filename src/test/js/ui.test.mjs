// Unit tests for the pure UI helpers. Run with: node --test src/test/js
// They import the very modules the browser loads, so a change here breaks the
// gate rather than only the UI.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

// The shipped registry, read from disk: themes.js loads the same file over HTTP at
// runtime, so these assertions cover the real data rather than the built-in
// fallback.
const registryPath = fileURLToPath(new URL('../../regicide/server/web/data/themes.json', import.meta.url));
const registry = JSON.parse(readFileSync(registryPath, 'utf8'));

import {
  formatDuration, discardValueOf, paymentLeft, paymentAfter, SUIT_POWERS,
  paySelectionValid, paySelectionAfter, attributeSeats, seatColour, seatBubbles, bubbleFor, historyEntry, historyRowParts, handOffNotes, revealsFor, revealTiming, REVEAL_TIMING, royalName, royalHealth, royalImmunityMark, matchAwards, statsRows,
} from '../../regicide/server/web/format.js';
import { themeInfo, backInfo, artUrl, backUrl, registryDefaultBack, jesterArt, themes, backs, themeJoker } from '../../regicide/server/web/themes.js';
import { suitSymbol, rankLabel } from '../../regicide/server/web/cards.js';

test('formatDuration renders m:ss and h:mm:ss', () => {
  assert.equal(formatDuration(0), '0:00');
  assert.equal(formatDuration(9), '0:09');
  assert.equal(formatDuration(65), '1:05');
  assert.equal(formatDuration(600), '10:00');
  assert.equal(formatDuration(3661), '1:01:01');
  assert.equal(formatDuration(undefined), '0:00');
  assert.equal(formatDuration(-5), '0:00');
});

test('discardValueOf prefers the server discard value', () => {
  assert.equal(discardValueOf({ id: '5H', value: 5, discardValue: 5 }), 5);
  // A future rule could make them differ; the client must follow the server.
  assert.equal(discardValueOf({ id: 'AH', value: 1, discardValue: 9 }), 9);
  assert.equal(discardValueOf({ id: 'AH', value: 1 }), 1);
  assert.equal(discardValueOf(null), 0);
});

test('paymentLeft counts down and never goes negative', () => {
  assert.equal(paymentLeft({ step4Required: 15, step4Paid: 0 }), 15);
  assert.equal(paymentLeft({ step4Required: 15, step4Paid: 6 }), 9);
  assert.equal(paymentLeft({ step4Required: 15, step4Paid: 15 }), 0);
  assert.equal(paymentLeft({ step4Required: 15, step4Paid: 20 }), 0);
  assert.equal(paymentLeft({}), 0);
});

test('paymentAfter shows what is still owed after the picked cards', () => {
  const state = { step4Required: 15, step4Paid: 5 }; // 10 left
  assert.equal(paymentAfter(state, [{ discardValue: 4 }]), 6);
  assert.equal(paymentAfter(state, [{ discardValue: 4 }, { discardValue: 6 }]), 0);
  assert.equal(paymentAfter(state, [{ discardValue: 12 }]), 0);
  assert.equal(paymentAfter(state, []), 10);
});

test('the shipped registry matches what the UI expects', () => {
  const ids = registry.themes.map((t) => t.id).sort();
  assert.deepEqual(ids, ['8bit', 'official', 'pokemon', 'simple']);
  const defaults = Object.fromEntries(registry.themes.map((t) => [t.id, t.defaultBack]));
  assert.deepEqual(defaults, {
    simple: 'red', pokemon: 'pokemon', '8bit': '8bit', official: 'official',
  });
  const byId = Object.fromEntries(registry.themes.map((t) => [t.id, t]));
  assert.deepEqual(byId.official.defaultJokers, ['official', 'official']);
  assert.deepEqual(byId.pokemon.defaultJokers, ['ditto', 'porygon']);
  assert.equal(byId.simple.defaultJokers, undefined, 'Simple asks for a random pair');
  assert.equal(byId['8bit'].defaultJokers, undefined, 'Standard asks for a random pair');
  const jokerIDs = registry.jokers.map((j) => j.id);
  for (const id of ['official', 'jester', 'ditto', 'porygon', 'bower', 'staff', 'ribbon', 'puppet']) {
    assert.ok(jokerIDs.includes(id), `${id} is in the catalogue`);
  }
  for (const retired of ['letterpress', 'house-clown', 'filigree', 'ruff', 'starlight', 'tambourine', 'bell', 'harlequin', 'vaudeville', 'minstrel', 'high-wheel']) {
    assert.ok(!jokerIDs.includes(retired), `${retired} is retired`);
  }
  const backIDs = registry.backs.map((b) => b.id);
  for (const t of registry.themes) {
    assert.ok(backIDs.includes(t.defaultBack), `${t.id} points at a real back`);
    assert.ok(t.dir && t.dir.startsWith('/img/'), `${t.id} has an image directory`);
  }
  assert.equal(registry.default, 'official');
  assert.equal(registry.defaultBack, 'black');
});

test('themeInfo falls back to a real theme for unknown ids', () => {
  const fallback = themeInfo('does-not-exist');
  assert.ok(fallback && fallback.id, 'fallback theme has an id');
  assert.equal(artUrl('does-not-exist', 'AS'), artUrl(fallback.id, 'AS'));
});

test('artUrl lowercases the card id and uses the theme directory', () => {
  const id = themeInfo(themes()[0].id).id;
  assert.match(artUrl(id, '10H'), /\/10h\.webp$/);
  assert.match(artUrl(id, 'KD'), /\/kd\.webp$/);
});

test('every registry back resolves to a file path', () => {
  for (const b of backs()) {
    assert.match(backUrl(b.id), /\.webp$/, `back ${b.id}`);
  }
  assert.match(backUrl('no-such-back'), /\.webp$/);
  assert.equal(registryDefaultBack(), backInfo(registryDefaultBack()).id);
});

test('jesterArt returns both Jesters from the catalogue', () => {
  // Node never calls loadThemes(), so this exercises the built-in fallback: two
  // identical faces from the joker catalogue, never a per-theme j1/j2 path. The
  // live registry (and an explicit choice) is covered by the browser smoke test.
  const [first, second] = jesterArt(themes()[0].id);
  assert.equal(first, second);
  assert.match(first, /^\/img\/jokers\/[a-z-]+\.webp$/);
  assert.match(jesterArt('official', 'no-such-face')[0], /^\/img\/jokers\//);
  assert.equal(themeJoker('pokemon'), themeJoker('pokemon'));
});

test('suitSymbol and rankLabel cover every suit and royal', () => {
  assert.equal(suitSymbol({ suit: 'spades' }), '♠');
  assert.equal(suitSymbol({ suit: 'hearts' }), '♥');
  assert.equal(suitSymbol({ suit: 'diamonds' }), '♦');
  assert.equal(suitSymbol({ suit: 'clubs' }), '♣');
  assert.equal(suitSymbol({ suit: 'none' }), '★');
  assert.equal(suitSymbol({ suit: 'bogus' }), '★');
  assert.equal(rankLabel(0), '★');
  for (const [rank, label] of [[1, 'A'], [10, '10'], [11, 'J'], [12, 'Q'], [13, 'K']]) {
    assert.equal(rankLabel(rank), label, `rank ${rank}`);
  }
});

test('the suit powers have one home and never go missing', () => {
  assert.deepEqual(SUIT_POWERS.map(([suit]) => suit), ['spades', 'hearts', 'diamonds', 'clubs']);
  for (const [, word] of SUIT_POWERS) assert.ok(word.length > 0);
});

test('joker catalogue: set pairs, no duplicate ids, the retired faces gone', () => {
  const jokers = registry.jokers || [];
  assert.ok(jokers.length >= 10, `${jokers.length} jokers`);
  const ids = jokers.map((j) => j.id);
  assert.equal(new Set(ids).size, ids.length, 'duplicate joker ids');
  for (const j of jokers) {
    assert.ok(j.path.startsWith('/img/jokers/'), `${j.id} path ${j.path}`);
    assert.ok(j.label && j.label.length > 0, `${j.id} has no label`);
    assert.ok(!j.label.includes('-'), `${j.id} label is a slug: ${j.label}`);
  }
  assert.ok(ids.includes(registry.defaultJoker), 'defaultJoker is not in the catalogue');
  // Official brings the Original twice; Pokémon brings Ditto and Porygon. Simple and
  // Standard ask the client for a pair, so they name none.
  const byId = Object.fromEntries(registry.themes.map((t) => [t.id, t]));
  assert.deepEqual(byId.official.defaultJokers, ['official', 'official']);
  assert.deepEqual(byId.pokemon.defaultJokers, ['ditto', 'porygon']);
  assert.equal(byId.simple.defaultJokers, undefined);
  assert.equal(byId['8bit'].defaultJokers, undefined);
  // Every named pair is real.
  for (const t of registry.themes) {
    for (const id of t.defaultJokers || []) {
      assert.ok(ids.includes(id), `${t.id} names ${id}`);
    }
  }
});

test('paySelection mirrors the engine rule for discarding several cards', () => {
  // Nothing selected, or a bad value, is never a payment.
  assert.equal(paySelectionValid(10, []), false);
  assert.equal(paySelectionValid(10, [undefined]), false);
  assert.equal(paySelectionValid(10, [-1]), false);

  // A batch may stop short of the total, and the last card may reach or pass it.
  assert.equal(paySelectionValid(17, [10, 7]), true);
  assert.equal(paySelectionValid(17, [10, 3]), true);
  assert.equal(paySelectionValid(17, [10, 10]), true); // the last card may overshoot
  assert.equal(paySelectionValid(10, [10]), true);

  // An earlier card may not already cover the attack (stop-at-threshold).
  assert.equal(paySelectionValid(10, [10, 2]), false);
  assert.equal(paySelectionValid(12, [12, 5]), false);
  assert.equal(paySelectionValid(12, [10, 5]), true); // 10 alone does not cover 12
  assert.equal(paySelectionValid(12, [10, 1, 5]), true);

  // Over-paying allowed: any batch is legal and the player ends it themselves.
  assert.equal(paySelectionValid(10, [10, 2], true), true);
  assert.equal(paySelectionValid(10, [20], true), true);

  assert.equal(paySelectionAfter(17, [10, 7]), 0);
  assert.equal(paySelectionAfter(17, [10, 3]), 4);
});

test('the host crown marks exactly one seat, and hand size reads against the limit', async () => {
  // seatSummary is the rail's whole data model without a DOM, which is what makes
  // this testable in node. The DOM shape is pinned by the browser screenshots.
  const { seatSummary, CROWN_PATH } = await import('../../regicide/server/web/coop.js');
  assert.equal(CROWN_PATH, '/img/brand/crown.svg', 'the host uses the brand crown');

  const room = {
    code: 'ABCDE', hostSeat: 1, capacity: 4, players: 3, lobby: false,
    seats: [
      { seat: 0, name: 'Agnes', ready: true, you: false, away: false },
      { seat: 1, name: 'Victoria', ready: true, you: true, away: false },
      { seat: 2, name: 'Pepin', ready: true, you: false, away: true },
    ],
    nextRules: { players: 3, maxHand: 6, jestersInTavern: 1 },
  };
  const state = {
    players: [
      { seat: 0, name: 'Agnes', handCount: 4, handLimit: 6, active: false },
      { seat: 1, name: 'Victoria', handCount: 6, handLimit: 6, active: true },
      { seat: 2, name: 'Pepin', handCount: 2, handLimit: 6, active: false },
    ],
  };

  const rows = room.seats.map((seat) => seatSummary(room, state, seat));
  assert.deepEqual(rows.map((r) => r.host), [false, true, false], 'one host');
  assert.deepEqual(rows.map((r) => r.count), ['4/6', '6/6', '2/6']);
  assert.deepEqual(rows.map((r) => r.handFull), [false, true, false]);
  assert.deepEqual(rows.map((r) => r.active), [false, true, false]);
  assert.equal(rows[2].away, true);
  assert.equal(rows[1].you, true);

  // Before the deal there are no counts, and the rail says so rather than 0/0.
  const undealt = room.seats.map((seat) => seatSummary(room, null, seat));
  assert.deepEqual(undealt.map((r) => r.count), ['—', '—', '—']);
  assert.deepEqual(undealt.map((r) => r.handFull), [false, false, false]);
});

test('a spectator reads the watch endpoint, a seat reads the room', async () => {
  // This is the bug that froze the first watched game: a spectator polling the seat
  // route with only a watch id gets 401 forever, so the board never updates.
  const { roomPath } = await import('../../regicide/server/web/coop.js');
  assert.equal(roomPath('G23MX', false, -1), '/api/rooms/G23MX');
  assert.equal(roomPath('G23MX', true, -1), '/api/rooms/G23MX/watch');
  assert.equal(roomPath('G23MX', true, 0), '/api/rooms/G23MX/watch?as=0');
  assert.equal(roomPath('G23MX', true, 2), '/api/rooms/G23MX/watch?as=2');
});

test('a co-op log attributes every line to the seat that acted', () => {
  // Only plays carry a seat; a draw or a shield is a consequence of that play and
  // still belongs to the same player on screen.
  const log = [
    { type: 'setup', turn: 0 },
    { type: 'enemy_reveal', turn: 1, seat: 0 },
    { type: 'play', turn: 1, seat: 0, cards: ['9C'] },
    { type: 'damage', turn: 1 },
    { type: 'draw', turn: 1 },
    { type: 'turn_end', turn: 1, seat: 1 },
    { type: 'play', turn: 2, seat: 1, cards: ['5H'] },
    { type: 'shield', turn: 2 },
    { type: 'yield', turn: 3, seat: 2 },
    { type: 'enemy_attack', turn: 3 },
  ];
  assert.deepEqual(attributeSeats(log), [null, 0, 0, 0, 0, null, 1, 1, 2, 2]);

  // A diamond draw round-robin names each recipient, and the lines that follow a draw
  // still belong to the seat that played the diamond. The draw used to move the
  // carried actor to the last seat drawn, so the next player's shield and the royal's
  // defeat carried the wrong dot (note 10).
  const roundRobin = [
    { type: 'enemy_reveal', turn: 1, seat: 0 },
    { type: 'play', turn: 1, seat: 0, cards: ['9D'] },
    { type: 'draw', turn: 1, seat: 1 },
    { type: 'draw', turn: 1, seat: 2 },
    { type: 'draw', turn: 1, seat: 1 },
    { type: 'shield', turn: 1 },
    { type: 'defeat', turn: 1 },
  ];
  assert.deepEqual(attributeSeats(roundRobin), [0, 0, 1, 2, 1, 0, 0]);

  // turn_end is dropped from the history and must not re-attribute anything.
  assert.deepEqual(attributeSeats([{ type: 'turn_end', turn: 1, seat: 3 }]), [null]);
  // Robust against an empty or absent log.
  assert.deepEqual(attributeSeats([]), []);
  assert.deepEqual(attributeSeats(undefined), []);

  // Seat colours are one order for the whole UI: rail, orbs, log.
  assert.deepEqual(
    [0, 1, 2, 3, 4, -1, null].map(seatColour),
    ['red', 'blue', 'green', 'black', '', '', ''],
  );
});

test('a seat bubble names the action and the cards behind it', () => {
  // A play is one event; a payment is one event per card, so the bubble must collect
  // the whole batch rather than report only its last card.
  const log = [
    { type: 'setup', turn: 0 },                                             // 0
    { type: 'enemy_reveal', turn: 1, seat: 0 },                             // 1
    { type: 'play', turn: 1, seat: 0, cards: ['9S'], amount: 9 },           // 2
    { type: 'shield', turn: 1 },                                            // 3
    { type: 'damage', turn: 1, amount: 9 },                                 // 4
    { type: 'suffer', turn: 1, cards: ['8C'], amount: 8, note: 'paid 8/9' },  // 5
    { type: 'suffer', turn: 1, cards: ['7H'], amount: 7, note: 'paid 15/9' }, // 6
    { type: 'play', turn: 2, seat: 1, cards: ['JH'], amount: 10 },          // 7
    { type: 'play', turn: 2, seat: 1, cards: ['J1'], amount: 0, note: 'jester: immunity cancelled' }, // 8
    { type: 'yield', turn: 3, seat: 2 },                                    // 9
  ];
  const actors = attributeSeats(log);
  assert.deepEqual(actors.slice(0, 3), [null, 0, 0]);

  // A single card prints its own value, so the bubble adds no number of its own.
  assert.deepEqual(bubbleFor(log, actors, 2), {
    seat: 0, text: 'Attacked with', cards: ['9S'], detail: '',
  });
  // Payment: captured from its last card, reported as the pair.
  assert.deepEqual(bubbleFor(log, actors, 6), {
    seat: 0, text: 'Defended with', cards: ['8C', '7H'], detail: '',
  });
  // A combo does need its total.
  const combo = [
    { type: 'play', turn: 1, seat: 0, cards: ['9S', '9H'], amount: 18 },
  ];
  assert.equal(bubbleFor(combo, attributeSeats(combo), 0).detail, '18');
  // A Jester is not an attack.
  assert.equal(bubbleFor(log, actors, 8).text, 'Cancelled immunity');
  assert.equal(bubbleFor(log, actors, 9).text, 'Yielded');

  // A defence is its own action (no play before it), and still reads correctly.
  const defence = [
    { type: 'suffer', turn: 4, seat: 1, cards: ['8C'], amount: 8, note: 'paid 8/9' },
    { type: 'suffer', turn: 4, seat: 1, cards: ['7H'], amount: 7, note: 'paid 15/9' },
    { type: 'enemy_attack', turn: 4, amount: 9, note: 'defended' },
    { type: 'turn_end', turn: 4, seat: 1 },
  ];
  assert.deepEqual(bubbleFor(defence, attributeSeats(defence), 1), {
    seat: 1, text: 'Defended with', cards: ['8C', '7H'], detail: '',
  });

  // One bubble per seat, newest wins: seat 0 last defended, so that is what shows.
  const bubbles = seatBubbles(log);
  assert.equal(bubbles.get(0).text, 'Defended with');
  assert.deepEqual(bubbles.get(0).cards, ['8C', '7H']);
  assert.equal(bubbles.get(1).text, 'Cancelled immunity');
  assert.equal(bubbles.get(2).text, 'Yielded');

  // Non-actions produce nothing at all.
  assert.equal(bubbleFor(log, actors, 1), null);
  assert.equal(bubbleFor(log, actors, 3), null);
  assert.equal(bubbleFor([], [], 0), null);
  assert.equal(bubbleFor(undefined, undefined, 0), null);
});

test('history copy names the recipient, the shortage and the next actor', () => {
  const state = {
    numPlayers: 2,
    players: [{ seat: 0, name: 'Bors' }, { seat: 1, name: 'Ysolde' }],
    rules: { passOnDefeat: false },
  };
  // A draw names who received the cards: "you drew 2" was ambiguous at a table (note 10).
  assert.equal(historyEntry({ type: 'draw', seat: 1, amount: 2 }, state).text, 'Ysolde drew 2 cards');
  assert.equal(historyEntry({ type: 'draw', seat: 1, amount: 1 }, state).text, 'Ysolde drew 1 card');
  // Solo keeps the old, shorter line.
  assert.equal(historyEntry({ type: 'draw', seat: 0, amount: 2 }, { numPlayers: 1 }).impact, '2 cards');

  // Hearts says how many actually went back, and what the card asked for.
  const short = historyEntry({ type: 'hearts', cards: ['5H'], amount: 3, note: 'requested 5' }, state);
  assert.equal(short.impact, '3 cards returned under the tavern (5 asked — the discard pile was short)');
  const full = historyEntry({ type: 'hearts', cards: ['5H'], amount: 5, note: 'requested 5' }, state);
  assert.equal(full.impact, '5 cards returned under the tavern');

  // The killing blow explains who faces the next royal, because a repeated turn
  // without an explanation reads as a bug (note 3).
  const kept = historyEntry({ type: 'defeat', cards: ['JD'], note: 'exact' }, state);
  assert.match(kept.impact, /the same player faces the next royal/);
  assert.match(kept.impact, /on top of the tavern/);
  const passed = historyEntry({ type: 'defeat', cards: ['JD'], note: 'discard' }, { ...state, rules: { passOnDefeat: true } });
  assert.match(passed.impact, /the turn passes to the next seat/);
  assert.match(passed.impact, /discard pile/);
});

test('a paid card line never prints undefined', () => {
  // The toast read "forfeited undefined" when a suffer event carried no amount
  // (campaign B12). The history line must degrade to zero, not the word.
  const line = historyEntry({ type: 'suffer', cards: ['2H'] }, { numPlayers: 1 });
  assert.ok(line);
  assert.ok(!/undefined/.test(JSON.stringify(line)), JSON.stringify(line));
});

test('a history row keeps the words in front of its cards', () => {
  // T1.6a: a helper characterisation, NOT the DOM guard. historyRowParts is pure, so
  // this test would still pass with fillCards'/replaceChildren restored; flattening its
  // own output would restate it even more closely. The expected runs are written out,
  // and the guard for the drawer is `ui smoke`'s ui.historyPrefix.* DOM checks.
  const row = (ev) => historyRowParts(historyEntry(ev, { numPlayers: 1 }));
  assert.deepEqual(row({ type: 'enemy_reveal', cards: ['JS'] }), [
    { text: 'Enemy appears: ' }, { cards: ['JS'] },
  ]);
  assert.deepEqual(row({ type: 'play', cards: ['10H'], amount: 10 }), [
    { text: 'Played ' }, { cards: ['10H'] },
  ]);
  assert.deepEqual(row({ type: 'defeat', cards: ['JD'], note: 'exact' }), [
    { text: 'Defeated ' }, { cards: ['JD'] },
  ]);
  // A recruit leads with its card, so its words follow it; the row still needs both.
  assert.deepEqual(row({ type: 'recruit', cards: ['7D'] }), [
    { cards: ['7D'] }, { text: ' joins your deck' },
  ]);
  assert.deepEqual(row({ type: 'suffer', cards: ['2H'], amount: 2, note: 'paid 2/2' }), [
    { text: 'Forfeited ' }, { cards: ['2H'] },
  ]);
});

test('a row with two card placeholders still emits its chips once', () => {
  // No historyEntry emits two {cards} today, but the helper is general: appending once
  // per placeholder duplicated the same chips. Keep every text run, place the chips at
  // the first placeholder, and emit them once (T1.6a).
  assert.deepEqual(historyRowParts({ text: 'Before {cards} middle {cards} after', cards: ['JS'] }), [
    { text: 'Before ' }, { cards: ['JS'] }, { text: ' middle ' }, { text: ' after' },
  ]);
});

test('a Jester choice in the log names the seat it picked', () => {
  const state = { players: [{ seat: 0, name: 'Jane' }, { seat: 1, name: 'Edith' }], numPlayers: 2 };
  const line = historyEntry({ type: 'choose_next_seat', seat: 0, amount: 1, note: 'seat chosen' }, state);
  assert.equal(line.text, 'Chose Edith to go next');
});

test('revealsFor gathers a whole attack, a whole defence, and the Jester', () => {
  // A play is one event; the damage that follows is not a second reveal.
  const playLog = [
    { type: 'play', seat: 1, cards: ['7S', 'AH'], amount: 9 },
    { type: 'damage', amount: 9 },
  ];
  assert.deepEqual(revealsFor(playLog, attributeSeats(playLog))[0], {
    kind: 'attack', seat: 1, cards: ['7S', 'AH'],
  });

  // A payment is one suffer event per card: one reveal with every card, in order.
  // The suffer events carry the payer, because a payment is its own action: without
  // the seat the defense reveal was dropped and the bubble kept the last attack.
  const pay = [
    { type: 'suffer', seat: 2, cards: ['8C'] },
    { type: 'suffer', seat: 2, cards: ['7H'] },
    { type: 'enemy_attack', amount: 10, note: 'defended' },
  ];
  assert.deepEqual(revealsFor(pay, attributeSeats(pay)), [{
    kind: 'defend', seat: 2, cards: ['8C', '7H'],
  }]);

  // A Jester has its own symbol; it is still a play with a seat.
  const jesterLog = [{ type: 'play', seat: 2, cards: ['J1'], note: 'jester: immunity cancelled' }];
  assert.deepEqual(revealsFor(jesterLog, attributeSeats(jesterLog))[0], {
    kind: 'jester', seat: 2, cards: ['J1'],
  });

  assert.deepEqual(revealsFor([{ type: 'damage' }], [0]), []);
});

test('revealsFor orders a royal defeat and the next royal entering', () => {
  // The engine logs the defeat, the recruit and the next reveal in one action. The
  // table must hear them in that order, after the blow that caused them.
  const log = [
    { type: 'play', seat: 1, cards: ['10C'], amount: 20 },
    { type: 'damage', amount: 20, note: 'total 20' },
    { type: 'defeat', cards: ['JS'], amount: 20, note: 'exact' },
    { type: 'recruit', cards: ['JS'] },
    { type: 'enemy_reveal', cards: ['JH'], seat: 1 },
  ];
  const items = revealsFor(log, attributeSeats(log));
  assert.deepEqual(items.map((i) => i.kind), ['attack', 'defeat', 'enter']);
  // Royal news carries no seat: a defeat is the table's, not the striker's. `exact` is
  // the engine's own word for the killing blow (note "exact"); it is what buys the
  // panel its longer hold, so it has to survive this transform (A3.2).
  assert.deepEqual(items[1], { kind: 'defeat', seat: null, cards: ['JS'], royal: true, exact: true });
  assert.deepEqual(items[2], { kind: 'enter', seat: null, cards: ['JH'], royal: true });

  // The last royal ends the game: a defeat with no reveal after it.
  const last = [{ type: 'defeat', cards: ['KS'], amount: 40 }, { type: 'win', note: 'gold' }];
  assert.deepEqual(revealsFor(last, attributeSeats(last)).map((i) => i.kind), ['defeat']);
});

test('royalName is the royal fallback before cardtext loads', () => {
  assert.equal(royalName('JS'), 'Jack of Spades');
  assert.equal(royalName('QD'), 'Queen of Diamonds');
  assert.equal(royalName('KH'), 'King of Hearts');
  // A non-royal keeps its id rather than printing "undefined".
  assert.equal(royalName('10C'), '10C');
  assert.equal(royalName(''), '');
});


test('matchAwards credits damage, draws, royals and Jesters to the right seats', () => {
  const log = [
    { type: 'play', seat: 0, cards: ['10S'] },
    { type: 'damage', amount: 10 },
    { type: 'play', seat: 1, cards: ['5H', '5D'] },
    { type: 'draw', seat: 1, amount: 5 },
    { type: 'play', seat: 2, cards: ['J1'] },
    { type: 'defeat', cards: ['JS'] },
    { type: 'play', seat: 0, cards: ['9S'] },
    { type: 'damage', amount: 9 },
    { type: 'defeat' },
  ];
  const awards = matchAwards(log, 3);
  const byKey = Object.fromEntries(awards.map((a) => [a.key, a]));
  assert.deepEqual(byKey.damage, { key: 'damage', label: 'Most Damage', amount: 19, seats: [0] });
  assert.deepEqual(byKey.drawn, { key: 'drawn', label: 'Most Drawn', amount: 5, seats: [1] });
  assert.deepEqual(byKey.slain, { key: 'slain', label: 'Most Slain Royals', amount: 1, seats: [0, 2] });
  assert.deepEqual(byKey.jesters, { key: 'jesters', label: 'Most Jesters', amount: 1, seats: [2] });
  const empty = matchAwards([], 3);
  assert.ok(empty.every((a) => a.amount === 0 && a.seats.length === 0));
});

import { yieldIsForced } from '../../regicide/server/web/format.js';
test('yieldIsForced predicate', () => {
  assert.equal(yieldIsForced([{ type: 'yield' }]), true);
  assert.equal(yieldIsForced([{ type: 'yield' }, { type: 'yield' }]), true);
  assert.equal(yieldIsForced([{ type: 'play' }, { type: 'yield' }]), false);
  assert.equal(yieldIsForced([]), false);
});

// The account sheet's five rows (ADR-016). Exactly five, in a fixed order, and medals that are dashes
// wherever the concept does not apply -- a zero there would read as "none" instead of "not counted".
test('statsRows: five rows, medals only where they mean something', () => {
  const rows = statsRows({
    solo: { games: 4, wins: 3, losses: 1, gold: 1, silver: 1, bronze: 0 },
    twoP: { games: 2, wins: 1, losses: 1, gold: '-', silver: '-', bronze: '-' },
    threeP: { games: 0, wins: 0, losses: 0, gold: '-', silver: '-', bronze: '-' },
    fourP: { games: 0, wins: 0, losses: 0, gold: '-', silver: '-', bronze: '-' },
    other: { games: 1, wins: 0, losses: 1, gold: '-', silver: '-', bronze: '-' },
  });
  assert.equal(rows.length, 5);
  assert.deepEqual(rows.map((r) => r.key), ['solo', 'twoP', 'threeP', 'fourP', 'other']);
  assert.deepEqual(rows.map((r) => r.label),
    ['Solo', 'Two players', 'Three players', 'Four players', 'Other']);
  assert.equal(rows[0].gold, '1');
  assert.equal(rows[1].gold, '-');
  // The invariant the whole feature is built on has to hold in the view too.
  for (const r of rows) assert.equal(r.games, r.wins + r.losses);
});

test('statsRows survives a missing account record', () => {
  const rows = statsRows(undefined);
  assert.equal(rows.length, 5);
  assert.equal(rows[0].games, 0);
  assert.equal(rows[0].gold, '0');
});

// A3.1: one pure function owns the reveal's choreography, and the panel durations are
// what a player feels. D-98: a play panel is 1.56 s, a royal panel 1.26 s, a multi-card
// play staggers its faces 80 ms apart, and the panel where a royal is defeated exactly
// holds 300 ms longer. Reduced motion is a flat 1000 ms fade with no stagger.
test('revealTiming: the panel durations, the stagger and the exact beat', () => {
  const one = revealTiming({ kind: 'attack', cards: ['9S'] });
  assert.equal(one.mode, 'fly');
  assert.equal(one.hold, 1100);
  assert.equal(one.stagger, 0, 'one card cannot stagger');
  assert.equal(one.total, 1100 + 420 + 40);

  const three = revealTiming({ kind: 'attack', cards: ['2C', '2S', '5D'] });
  assert.equal(three.stagger, 80);
  assert.equal(three.total, 1100 + 2 * 80 + 420 + 40, 'the panel waits for its last face');

  // A payment is one panel of several cards: the bundle leaves together, so no stagger.
  const pay = revealTiming({ kind: 'defend', cards: ['8C', '3D'] });
  assert.equal(pay.mode, 'fly');
  assert.equal(pay.stagger, 80);
  assert.equal(pay.total, 1100 + 80 + 420 + 40);

  const royal = revealTiming({ kind: 'defeat', cards: ['JS'], royal: true });
  assert.equal(royal.mode, 'fade');
  assert.equal(royal.hold, 1000);
  assert.equal(royal.total, 1000 + 260);

  const exact = revealTiming({ kind: 'defeat', cards: ['JS'], royal: true, exact: true });
  assert.equal(exact.hold, 1300, 'the exact kill is held, not lengthened by a second panel');
  assert.equal(exact.total, 1300 + 260);
  assert.equal(REVEAL_TIMING.exactHold, 300);

  // Reduced motion: flat hold, a fade, and no stagger even on a three-card play.
  const still = revealTiming({ kind: 'attack', cards: ['2C', '2S', '5D'] }, { still: true });
  assert.equal(still.mode, 'fade');
  assert.equal(still.hold, 1000);
  assert.equal(still.stagger, 0);
  assert.equal(still.total, 1000 + 260);
});

// A3.5, the other half of the parity proof: the same fixture the Go test reads, summed
// the way the browser sums it (revealsFor -> revealTiming). If the server and the client
// disagree about what counts as one panel, one of the two tests goes red.
test('revealBudget fixture: the browser sums the same milliseconds as the server', async () => {
  const { readFileSync } = await import('node:fs');
  const doc = JSON.parse(readFileSync(new URL('../data/reveal-budget.json', import.meta.url), 'utf8'));
  assert.ok(doc.cases.length > 0, 'the fixture must carry cases');
  for (const tc of doc.cases) {
    const items = revealsFor(tc.events, attributeSeats(tc.events));
    const total = items.reduce((sum, item) => sum + revealTiming(item).total, 0);
    assert.equal(total, tc.ms, `${tc.name}: the browser holds ${total}ms, the fixture says ${tc.ms}ms`);
  }
});

// ------------------------------------------------------------------- A7 hand-off
// The two tests above are the same fixture; these read src/test/data/hand-off.json, one
// real three-seat game trimmed to the stretches the line reads. The moment itself is
// rare (1.92 a game), so a seeded game cannot be steered to it in the smoke; the log is
// the only honest source.

const handOffDoc = JSON.parse(readFileSync(new URL('../data/hand-off.json', import.meta.url), 'utf8'));

function handOffCase(name) {
  const tc = handOffDoc.cases.find((c) => c.name === name);
  assert.ok(tc, `the fixture has no case named "${name}"`);
  return tc;
}

// notesOf renders the annotations the drawer would print, so a test compares whole lines
// rather than digging into a Map. An extra or a missing line fails the deepEqual. A case
// with its own room overrides the table's seat book: the bot mark is a table fact, not a
// fact about the log.
function notesOf(tc) {
  return [...handOffNotes(tc.events, tc.room || handOffDoc.room)].map(([ev, note]) => ({
    play: (ev.cards || []).join(' '),
    left: note.left,
    note: note.note,
    text: note.text,
  }));
}

const sumOf = (events, type) => events.filter((ev) => ev.type === type).reduce((n, ev) => n + (ev.amount || 0), 0);

test('royal health is the engine table and 0 for a card the table never fights', () => {
  assert.equal(royalHealth('JS'), 20);
  assert.equal(royalHealth('QD'), 30);
  assert.equal(royalHealth('KH'), 40);
  assert.equal(royalHealth('5H'), 0);
  assert.equal(royalHealth(''), 0);
  assert.equal(royalHealth(undefined), 0);
});

// B11: a co-op room hides the enemy head, so the royal itself must carry the immunity
// signal — and must NOT lose it at the Jester play that breaks the block, the exact
// moment the hand cards' own mark is removed.
test('royalImmunityMark is absent while the block holds, because the royal power is working', () => {
  const mark = royalImmunityMark({ enemy: { suit: 'spades' }, immunityCancelled: false });
  assert.equal(mark.present, false, 'the royal wears nothing while its own power works');
  assert.equal(mark.broken, false);
  assert.equal(mark.title, '');
});

test('royalImmunityMark appears on the royal, broken, after the Jester disables its power', () => {
  const mark = royalImmunityMark({ enemy: { suit: 'hearts' }, immunityCancelled: true });
  assert.equal(mark.present, true, 'the royal is marked once its immunity is the disabled power');
  assert.equal(mark.broken, true);
  assert.equal(mark.title, 'hearts immunity is disabled - suit powers are live again.');
});

test('royalImmunityMark is absent for a royal without a suit', () => {
  assert.deepEqual(royalImmunityMark({ enemy: { suit: 'none' } }), { present: false, broken: false, title: '' });
  assert.deepEqual(royalImmunityMark({}), { present: false, broken: false, title: '' });
  assert.deepEqual(royalImmunityMark(null), { present: false, broken: false, title: '' });
});

test('the very next action finishing the royal gives that play a hand-off line', () => {
  const tc = handOffCase('the next action finishes the royal');
  assert.deepEqual(notesOf(tc), tc.want);
  // The sentence is what the operator reads, so it is asserted here and not only in the
  // fixture: the royal by name, the health left, and the seat that finished it.
  assert.equal(tc.want[0].text, 'left the Jack of Hearts at 3 — Alfred finished it');
  assert.equal(tc.want[0].note, 'total 3');
});

test('a kill that lands a later action is not the hand-off (1.92 a game against 18.5)', () => {
  const tc = handOffCase('the next action finishes the royal');
  const notes = handOffNotes(tc.events, handOffDoc.room);
  const leaving = tc.events.find((ev) => ev.type === 'play' && (ev.cards || []).join(' ') === '10S');
  assert.ok(leaving, 'the fixture must carry the play that left the Jack of Hearts at 7');
  // The same royal IS finished in this stretch — two actions after this play — so under
  // the loose definition this play would carry a line, and that definition marks half the
  // drawer. This is the assertion the whole tight/loose choice rests on.
  assert.equal(notes.has(leaving), false);
  const falls = tc.events.filter((ev) => ev.type === 'defeat' && ev.cards[0] === 'JH');
  assert.equal(falls.length, 1, 'the stretch must contain the Jack of Hearts falling');
});

test('a royal that never falls produces no line', () => {
  const tc = handOffCase('nobody kills the royal');
  const royal = tc.events.find((ev) => ev.type === 'enemy_reveal').cards[0];
  assert.equal(royal, 'KD', 'the lost game must name the royal');
  assert.equal(tc.events.some((ev) => ev.type === 'defeat' && ev.cards[0] === royal), false);
  assert.ok(tc.events.filter((ev) => ev.type === 'play').length >= 5, 'the royal must survive several plays');
  assert.equal(tc.events[tc.events.length - 1].type, 'lose', 'the slice ends in the loss, not another reveal');
  assert.deepEqual(notesOf(tc), []);
});

test('a payment between the play and the kill is not the very next action', () => {
  const tc = handOffCase('a payment between them is not the very next action');
  // Every play in this stretch is followed by its player's step-4 payment, so the Queen
  // of Clubs is finished four times over and never on the next action.
  assert.deepEqual(notesOf(tc), []);
  assert.equal(tc.events.filter((ev) => ev.type === 'defeat' && ev.cards[0] === 'QC').length, 1);
  assert.ok(tc.events.some((ev) => ev.type === 'suffer'), 'the stretch must carry the payment');
});

test('the leftover counts the damage event, not the play attack (clubs double)', () => {
  const tc = handOffCase("the leftover comes from the damage event, not the play's attack");
  assert.deepEqual(notesOf(tc), tc.want);
  assert.equal(tc.want[0].text, 'left the King of Hearts at 6 — Alfred finished it');
  // Two clubs plays double in this stretch (2C is 2 attack and 4 damage, AC 3D is 4 and
  // 8). Read the same stretch both ways: the damage events leave 6, the plays' amounts
  // leave 12. The line must say 6, so an implementation reading play.amount fails here.
  const reveal = tc.events.findIndex((ev) => ev.type === 'enemy_reveal' && ev.cards[0] === 'KH');
  const annotated = tc.events.findIndex((ev) => ev.type === 'play' && (ev.cards || []).join(' ') === 'AC 3D');
  const killing = tc.events.findIndex((ev, i) => i > annotated && ev.type === 'play');
  assert.ok(reveal >= 0 && killing > annotated && annotated > reveal, 'the stretch must carry the reveal, the play and the kill');
  const stretch = tc.events.slice(reveal, killing);
  assert.equal(sumOf(stretch, 'damage'), 34);
  assert.equal(sumOf(stretch, 'play'), 28);
  assert.equal(royalHealth('KH') - sumOf(stretch, 'damage'), tc.want[0].left);
  assert.equal(royalHealth('KH') - sumOf(stretch, 'play'), 12);
});

test('the line still prints on the last royal, where no new enemy follows', () => {
  const tc = handOffCase("the leftover comes from the damage event, not the play's attack");
  // The hand-off there is finished by the game-winning blow: defeat, recruit, tier, win,
  // and no enemy_reveal after it. A line that needed the next royal to exist would drop
  // exactly the moment a table remembers.
  const last = tc.events[tc.events.length - 1];
  assert.equal(last.type, 'win');
  assert.equal(tc.events.some((ev) => ev.type === 'enemy_reveal' && ev.cards[0] !== 'KH' && tc.events.indexOf(ev) > tc.events.findIndex((e) => e.type === 'defeat' && e.cards[0] === 'KH')), false);
  assert.equal(notesOf(tc).length, 1);
});

test('a human handing the kill to a bot prints, and names the bot', () => {
  const tc = handOffCase('a human hands the kill to a bot');
  assert.deepEqual(notesOf(tc), tc.want);
  assert.equal(tc.want[0].text, 'left the Jack of Clubs at 3 — Edith (bot) finished it');
});

test('a human handing the kill to another human names both humans and marks neither as a bot', () => {
  const tc = handOffCase('a human hands the kill to another human');
  assert.ok(tc.room, 'this case needs its own table: the global room marks the killer as a bot');
  const leaving = tc.room.seats.find((s) => s.seat === 1);
  const killer = tc.room.seats.find((s) => s.seat === 2);
  assert.equal(leaving.bot, false);
  assert.equal(killer.bot, false);
  assert.ok(leaving.name && killer.name, 'both humans in this hand-off are named');
  assert.deepEqual(notesOf(tc), tc.want);
  // The line names the human who finished the royal, with no bot mark on either seat.
  assert.equal(tc.want[0].text, `left the Jack of Clubs at 3 — ${killer.name} finished it`);
  assert.equal(tc.want[0].text.includes('(bot)'), false);
  // The same events read at the global table do mark that seat: the room override, not
  // the log, is what makes this a human-to-human case.
  assert.equal([...handOffNotes(tc.events, handOffDoc.room)][0][1].text,
    'left the Jack of Clubs at 3 — Edith (bot) finished it');
});

test('a killing action carries no line of its own', () => {
  const tc = handOffCase('a human hands the kill to a bot');
  const notes = handOffNotes(tc.events, handOffDoc.room);
  const plays = tc.events.filter((ev) => ev.type === 'play');
  const last = plays[plays.length - 1];
  assert.equal(last.seat, 2, 'the stretch must end on the bot seat acting');
  // The last play is the killing action: it ends the royal itself, so there is nothing
  // left over for anyone to finish. The one line in the stretch belongs to the play above.
  assert.equal(notes.has(last), false);
  assert.equal(tc.events.some((ev) => ev.type === 'defeat' && ev.cards[0] === 'JC'), true);
  assert.equal(notes.size, 1);
});

test('the same seat finishing its own blow is not a hand-off', () => {
  // No real game reaches this: a play that leaves the royal alive passes the turn, and the
  // only road back to the same seat is a Jester's choice, which is an action of its own.
  // The rule still has to hold — cmd/legible skips the same seat for the same reason — so
  // this log is built here rather than trimmed from a game.
  const log = [
    { turn: 1, type: 'enemy_reveal', cards: ['JS'], seat: 1 },
    { turn: 1, type: 'play', cards: ['5H'], amount: 5, seat: 1 },
    { turn: 1, type: 'damage', amount: 5, seat: 1, note: 'total 5' },
    { turn: 2, type: 'play', cards: ['AH', '4D'], amount: 15, seat: 1 },
    { turn: 2, type: 'damage', amount: 15, seat: 1, note: 'total 20' },
    { turn: 2, type: 'defeat', cards: ['JS'], amount: 20, seat: 1, note: 'exact' },
  ];
  const room = { seats: [{ seat: 1, name: 'Edith', bot: true }] };
  assert.equal(handOffNotes(log, room).size, 0);
  // The same log with the killing play given to another seat does print, so the zero above
  // is the seat rule and not a log the function cannot read.
  const shared = log.map((ev, i) => (i === 3 ? { ...ev, seat: 2 } : ev));
  const notes = handOffNotes(shared, room);
  assert.equal(notes.size, 1);
  assert.equal(notes.get(shared[1]).text, 'left the Jack of Spades at 15 — seat 3 finished it');
});

test('the replay viewer window: the prefix before the step carries the hand-off', () => {
  // The replay server sends the whole log before the step on screen (priorLog) plus the
  // step's own events, and the viewer concatenates the two. The killing step here is the
  // play of 9D: the note must survive that split, and the prior action alone must fail.
  const tc = handOffCase('the next action finishes the royal');
  const killing = tc.events.findIndex((ev) => ev.type === 'play' && (ev.cards || []).join(' ') === '9D');
  assert.ok(killing > 0, 'the fixture must carry the killing play');
  const prior = tc.events.slice(0, killing);
  const current = tc.events.slice(killing);
  const notes = handOffNotes([...prior, ...current], handOffDoc.room);
  assert.equal(notes.size, 1);
  // The note rides on the leaving play, an event from the prefix, never on the step's own
  // events: that is why the viewer ties the note to the royal that falls in the step
  // instead of looking it up on the step's events.
  const leaving = prior.find((ev) => notes.has(ev));
  assert.equal((leaving.cards || []).join(' '), '4D');
  const fallen = current.filter((ev) => ev.type === 'defeat').map((ev) => (ev.cards || [])[0]);
  const note = [...notes.values()].find((n) => fallen.includes(n.royal));
  assert.ok(note, 'the step that fells the Jack of Hearts must find its note');
  assert.equal(note.text, 'left the Jack of Hearts at 3 — Alfred finished it');
  // The action before the step alone is a window the rule cannot read: it holds no reveal
  // and no running damage, so no note. The prefix, not the prior action, is what fires.
  const leavingAt = tc.events.indexOf(leaving);
  const oneAction = tc.events.slice(leavingAt, killing);
  assert.equal(handOffNotes([...oneAction, ...current], handOffDoc.room).size, 0);
});
