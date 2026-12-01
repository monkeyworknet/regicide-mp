// Unit tests for the screen copy pools and the two fixed result lines. These
// import the module the browser loads, so the assertions cover the real strings.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

import {
  headlines, ledes, victories, losses, noAnswer,
  word, pickLine, resultHeading, wonLine, defeatLine, turnLine, boardNews,
} from '../../regicide/server/web/voice.js';

// The pools are functions, not arrays: a line is read from the active catalogue when it
// is drawn, so a locale picked in settings reaches the next render.
const pools = { headlines, ledes, victories, losses };

const indexHTML = readFileSync(
  fileURLToPath(new URL('../../regicide/server/web/index.html', import.meta.url)),
  'utf8',
);

test('every copy pool is deep enough to rotate without repeating', () => {
  for (const [name, pool] of Object.entries(pools)) {
    const lines = pool();
    assert.ok(lines.length >= 5, `${name} holds only ${lines.length} lines`);
  }
});

test('copy pool entries are unique, trimmed and free of double spaces', () => {
  for (const [name, pool] of Object.entries(pools)) {
    const lines = pool();
    assert.equal(new Set(lines).size, lines.length, `${name} has a duplicate`);
    for (const line of lines) {
      assert.equal(line, line.trim(), `${name} entry has stray whitespace: ${JSON.stringify(line)}`);
      assert.ok(!/\s{2}/.test(line), `${name} entry has a double space: ${JSON.stringify(line)}`);
      assert.ok(line.length > 0, `${name} entry is empty`);
    }
  }
});

test('menu lines are sentences and result headings are not', () => {
  for (const line of [...headlines(), ...ledes()]) {
    assert.ok(line.endsWith('.'), `menu line should end in a full stop: ${line}`);
  }
  for (const line of [...victories(), ...losses()]) {
    assert.ok(!line.endsWith('.'), `result heading should carry no full stop: ${line}`);
  }
});

test('no victory title claims the word victory above the tier line', () => {
  for (const line of victories()) {
    assert.ok(!/victory/i.test(line), `victory title repeats the tier word: ${line}`);
  }
});

test('resultHeading picks from the pool that matches the outcome', () => {
  assert.equal(resultHeading(true, () => 0), victories()[0]);
  assert.equal(resultHeading(false, () => 0), losses()[0]);
  assert.ok(victories().includes(resultHeading(true, () => 0.62)));
  assert.ok(losses().includes(resultHeading(false, () => 0.62)));
});

test('neither result pool claims the word on the other screen', () => {
  for (const line of losses()) {
    assert.ok(!/victory/i.test(line), `loss heading mentions victory: ${line}`);
  }
});

test('no loss heading names a specific loss reason', () => {
  // The heading is drawn before the reason is known to the pool, so a line that
  // says "ran out of cards" would caption a shortfall loss wrongly.
  for (const line of losses()) {
    assert.ok(!/ran out|empty|could not pay|no cards/i.test(line), `loss heading names a reason: ${line}`);
  }
});

test('victory and loss headings never collide', () => {
  // The two pools are the two halves of the same sentence; a shared line would
  // make a win and a loss indistinguishable at a glance.
  const overlap = victories().filter((line) => losses().includes(line));
  assert.deepEqual(overlap, []);
});

test('pickLine draws the entry the injected random selects', () => {
  assert.equal(pickLine(['a', 'b', 'c'], () => 0), 'a');
  assert.equal(pickLine(['a', 'b', 'c'], () => 0.5), 'b');
  assert.equal(pickLine(['a', 'b', 'c'], () => 0.999999), 'c');
  assert.equal(pickLine(['a'], () => 1), 'a', 'a rand of 1 must not read past the end');
  assert.equal(pickLine([], () => 0.5), '', 'an empty pool renders nothing');
  assert.equal(pickLine(null), '');
});

test('every pool entry is reachable from some draw', () => {
  for (const [name, pool] of Object.entries(pools)) {
    const lines = pool();
    const seen = new Set();
    for (let i = 0; i < lines.length; i += 1) {
      seen.add(pickLine(lines, () => (i + 0.5) / lines.length));
    }
    assert.equal(seen.size, lines.length, `${name} has an unreachable entry`);
  }
});

test('word spells the shortfalls that can actually occur', () => {
  assert.equal(word(0), 'no');
  assert.equal(word(9), 'nine');
  assert.equal(word(11), 'eleven');
  assert.equal(word(20), 'twenty');
  assert.equal(word(21), '21', 'past twenty the number is printed as digits');
  assert.equal(word(-3), 'no');
});

test('wonLine reports turns and Jesters spent', () => {
  assert.equal(wonLine({ turnNo: 34, jestersUsed: 2 }), 'Twelve down in 34 turns. Two Jesters spent.');
  assert.equal(wonLine({ turnNo: 27, jestersUsed: 1 }), 'Twelve down in 27 turns. One Jester spent.');
  assert.equal(wonLine({ turnNo: 19, jestersUsed: 0 }), 'Twelve down in 19 turns. No Jesters spent.');
  assert.equal(wonLine({ turnNo: 1, jestersUsed: 1 }), 'Twelve down in 1 turn. One Jester spent.');
  assert.equal(wonLine({}), 'Twelve down in 0 turns. No Jesters spent.');
  // Co-op: a Jester is a card in a play, not the solo flip.
  assert.equal(
    wonLine({ turnNo: 45, jestersUsed: 0 }, { coop: true, jesters: 2 }),
    'Twelve down in 45 turns. Two Jesters played.',
  );
  assert.equal(
    wonLine({ turnNo: 45, jestersUsed: 0 }, { coop: true, jesters: 0 }),
    'Twelve down in 45 turns. No Jesters played.',
  );
});

test('defeatLine quotes the shortfall in words', () => {
  const lost = {
    lostReason: 'cannot_defend',
    step4Required: 20,
    step4Paid: 0,
    hand: [{ discardValue: 2 }, { discardValue: 7 }],
  };
  assert.equal(defeatLine(lost), 'Short by eleven.');
  assert.equal(defeatLine({ ...lost, step4Paid: 6 }), 'Short by five.');
  assert.equal(defeatLine({ ...lost, hand: [] }), 'Short by twenty.');
});

test('defeatLine falls back to the plain loss line when nothing is owed', () => {
  const odd = { lostReason: 'cannot_defend', step4Required: 5, step4Paid: 0, hand: [{ discardValue: 9 }] };
  assert.equal(defeatLine(odd), noAnswer());
  assert.equal(defeatLine({ lostReason: 'cannot_act', hand: [] }), noAnswer());
  assert.equal(defeatLine(null), noAnswer());
});

test('the no-JS fallback in index.html is one of the pool lines', () => {
  // index.html ships a headline and a lede for a browser that never runs app.js.
  // If a pool edit forgets them, the file claims copy the pools no longer hold.
  const headline = indexHTML.match(/<h1>([^<]+)<\/h1>/);
  const lede = indexHTML.match(/<p class="lede">([^<]+)<\/p>/);
  assert.ok(headline, 'index.html should carry a static headline');
  assert.ok(lede, 'index.html should carry a static lede');
  assert.ok(headlines().includes(headline[1]), `static headline is not a pool line: ${headline[1]}`);
  assert.ok(ledes().includes(lede[1]), `static lede is not a pool line: ${lede[1]}`);
});

test('defeatLine matches the engine defensive loss that pays part of the attack', () => {
  // transition.go can lose after a partial payment; the shortfall is then
  // (required - paid) - hand, exactly as the engine compares them.
  const partial = {
    lostReason: 'cannot_defend',
    step4Required: 20,
    step4Paid: 12,
    hand: [{ discardValue: 3, value: 3 }, { discardValue: 4, value: 4 }],
  };
  assert.equal(defeatLine(partial), 'Short by one.');
});

test('defeatLine reads a card that only carries value', () => {
  const bare = { lostReason: 'cannot_defend', step4Required: 10, step4Paid: 0, hand: [{ value: 7 }] };
  assert.equal(defeatLine(bare), 'Short by three.');
  assert.equal(defeatLine({ ...bare, hand: [{}] }), 'Short by ten.');
});

// ---------------------------------------------------------------- board news (A5.3)
// The board has one voice: turnLine is the sentence the co-op banner prints and the
// live region announces, and boardNews is the diff that decides what the region says
// after a render. Both are pure, so the four announcements are asserted here by their
// exact words and the silence is asserted as an empty string.

// facts is a boardFacts snapshot as app.js builds it, with only the named fields changed.
function facts(over = {}) {
  return {
    turnNo: 3, seat: 0, mine: true, who: 'Someone', waiting: '', paying: false,
    canFlip: false, canYield: false, won: false, lost: false, lostNote: '',
    royal: 'Jack of Spades', total: 20, left: 20, base: 10, landing: 10,
    ...over,
  };
}

test('turnLine is the turn, in the board\'s own words', () => {
  assert.equal(turnLine(facts()), 'Your turn — play a card');
  assert.equal(turnLine(facts({ canFlip: true })), 'Your turn — play a card, flip a Jester');
  assert.equal(turnLine(facts({ canFlip: true, canYield: true })), 'Your turn — play a card, flip a Jester, or yield');
  assert.equal(turnLine(facts({ canYield: true })), 'Your turn — play a card or yield');
  assert.equal(turnLine(facts({ paying: true })), 'Pay the attack — discard cards from your hand');
  assert.equal(turnLine(facts({ mine: false, who: 'Blanche' })), 'Blanche is playing');
  assert.equal(turnLine(facts({ mine: false, who: 'Blanche', paying: true })), 'Blanche is paying');
  assert.equal(turnLine(facts({ waiting: 'Blanche' })), 'Waiting for Blanche — the table resumes when they come back');
  assert.equal(turnLine(facts({ won: true })), 'The castle is empty — the table won');
  assert.equal(turnLine(facts({ lost: true, lostNote: 'Blanche could not pay' })), 'The table lost — Blanche could not pay');
  assert.equal(turnLine(facts({ lost: true })), 'The table lost');
  assert.equal(turnLine(null), '');
});

test('boardNews announces whose turn it is, once per turn', () => {
  assert.equal(boardNews(facts(), facts({ turnNo: 4 })), 'Your turn — play a card');
  // The seat that acts next is the change, not the turn number alone.
  assert.equal(boardNews(facts(), facts({ seat: 1, mine: false, who: 'Blanche' })), 'Blanche is playing');
  // The first frame of a table is what the page just loaded, not a change.
  assert.equal(boardNews(null, facts()), '');
});

test('boardNews announces the royal\'s health and what its attack leaves', () => {
  // Same royal, three points further down: the counter beside it, said aloud.
  assert.equal(boardNews(facts(), facts({ left: 17 })), 'Jack of Spades at 17 of 20');
  // A spade moved the attack: the outcome, not a bare count.
  assert.equal(
    boardNews(facts(), facts({ landing: 6 })),
    'Jack of Spades attacks for 10 — 6 of 10 left',
  );
  // Both in one action is one sentence, and the royal is named once.
  assert.equal(
    boardNews(facts(), facts({ left: 4, landing: 0 })),
    'Jack of Spades at 4 of 20 — 0 of 10 attack left',
  );
});

test('boardNews says nothing when nothing changed', () => {
  assert.equal(boardNews(facts(), facts()), '');
  // A royal's arrival and fall are the reveal channel's sentence: no second voice.
  assert.equal(boardNews(facts(), facts({ royal: 'Queen of Hearts', total: 30, left: 30 })), '');
  assert.equal(boardNews(facts(), facts({ royal: '', total: 0, left: 0 })), '');
});

test('boardNews announces the end of the game once', () => {
  const won = facts({ won: true });
  assert.equal(boardNews(facts(), won), 'The castle is empty — the table won');
  // Every render after the win says nothing again.
  assert.equal(boardNews(won, won), '');
  const lost = facts({ lost: true, lostNote: 'Blanche could not pay' });
  assert.equal(boardNews(facts(), lost), 'The table lost — Blanche could not pay');
  assert.equal(boardNews(lost, lost), '');
});

test('boardNews treats a restart as another deal, not as news', () => {
  // A finished game going live again, or a count that restarts, is a new table.
  assert.equal(boardNews(facts({ won: true }), facts({ turnNo: 1 })), '');
  assert.equal(boardNews(facts({ turnNo: 12 }), facts({ turnNo: 1, left: 8 })), '');
});
