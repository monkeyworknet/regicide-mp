// The lesson player's pure half, tested against the real lesson file.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

import { stepAt, cardsToOutline, stripView, cardLabel, cardsSentence } from '../../regicide/server/web/tutorial.js';

const HERE = dirname(fileURLToPath(import.meta.url));
const LESSONS = join(HERE, '../../regicide/tutorial/data');

// parseExpect mirrors regicide/tutorial's grammar ONLY so this test can read the shipped
// file's readable form. Nothing in the browser does this: the wire carries the parsed step.
function parseExpect(expect) {
  const fields = String(expect).trim().split(/\s+/);
  if (fields.length === 1 && fields[0] === 'jester') return { kind: 'flip_jester', cards: [] };
  if (fields.length === 2 && fields[0] === 'end' && fields[1] === 'payment') return { kind: 'end_payment', cards: [] };
  if (fields.length === 2 && (fields[0] === 'play' || fields[0] === 'pay')) {
    return {
      kind: fields[0] === 'play' ? 'play' : 'pay_damage',
      cards: fields[1].split('+').map((id) => ({ id: id.toUpperCase() })),
    };
  }
  throw new Error(`cannot parse expect ${expect}`);
}

const lessons = readdirSync(LESSONS)
  .filter((f) => f.endsWith('.json'))
  .map((f) => JSON.parse(readFileSync(join(LESSONS, f), 'utf8')))
  .map((l) => ({
    ...l,
    // A tour or watch step is narration: it asks for no action, so it carries no expect and no cards.
    // The wire shape still needs a kind, which the file states.
    steps: l.steps.map((s) => ({
      ...s,
      ...(s.kind === 'tour' || s.kind === 'watch' ? { kind: s.kind, cards: [] } : parseExpect(s.expect)),
    })),
  }));

test('the shipped lessons parse into the wire shape', () => {
  assert.ok(lessons.length > 0, 'no lessons on disk');
  for (const l of lessons) {
    assert.ok(l.steps.length > 0, `${l.id} has no steps`);
    for (const [i, s] of l.steps.entries()) {
      assert.equal(s.seq, i + 1, `${l.id}: step ${i + 1} has seq ${s.seq}`);
      assert.ok(s.why && s.why.length > 0, `${l.id} step ${s.seq}: no narration`);
      assert.ok(
        ['play', 'pay_damage', 'flip_jester', 'end_payment', 'tour', 'watch'].includes(s.kind),
        `${l.id} step ${s.seq}: unknown kind ${s.kind}`,
      );
      if (s.kind === 'play' || s.kind === 'pay_damage') {
        assert.ok(s.cards.length > 0, `${l.id} step ${s.seq}: a ${s.kind} step must name its cards`);
      }
    }
  }
});

test('stripView tells the player where they are, and never invents a step', () => {
  const l = lessons[0];
  // The first step may be a tour stop, which names no cards; the assertion about card names belongs to
  // the first step that asks for a move.
  const firstIndexOfCards = l.steps.findIndex((s) => s.cards.length > 0);
  const first = stripView({ steps: l.steps, index: firstIndexOfCards, state: 'lesson', title: l.title });
  assert.equal(first.count, `Step ${firstIndexOfCards + 1} of ${l.steps.length}`);
  assert.equal(first.line, l.steps[firstIndexOfCards].why);
  // The step's cards are named in the strip, so "a pair of 5s" can never be ambiguous when the
  // hand holds three of them (the operator's bug).
  assert.equal(first.cards, l.steps[firstIndexOfCards].cards.map((c) => cardLabel(c.id)).join(' '));
  assert.ok(first.cards.length > 0, 'the first step names no cards');

  const free = stripView({ steps: l.steps, index: 0, state: 'free' });
  assert.equal(free.back, true);
  assert.equal(free.cards, undefined, 'a script the player left must not keep naming cards');
  assert.match(free.line, /left the script/);

  const done = stripView({ steps: l.steps, index: l.steps.length, state: 'done' });
  assert.equal(done.count, 'Lesson complete');
  assert.equal(done.back, false);
});

test('cardLabel reads like the face, and cardsSentence names the step', () => {
  assert.equal(cardLabel('5S'), '5♠');
  assert.equal(cardLabel('10H'), '10♥');
  assert.equal(cardLabel('KD'), 'K♦');
  assert.equal(cardLabel(''), '');
  assert.equal(cardsSentence({ cards: [{ id: '5S' }, { id: '5C' }] }), '5♠ 5♣');
  assert.equal(cardsSentence({ cards: [] }), '');
  assert.equal(cardsSentence(null), '');
});

test('every play/pay step names its cards, so no step can be guessed at', () => {
  for (const l of lessons) {
    for (const st of l.steps) {
      if (st.kind === 'play' || st.kind === 'pay_damage') {
        assert.ok(st.cards.length > 0, `${l.id} step ${st.seq} names no cards`);
        assert.match(cardsSentence(st), /[♠♥♦♣]{1}/, `${l.id} step ${st.seq}: the strip would name nothing`);
      }
    }
  }
});

test('stripView names the right chapter on every step', () => {
  const l = lessons[0];
  const expected = [
    'the table','the table','the table','the table','the table',
    'the turn','the turn','the turn','the turn',
    'the kill','the kill','the kill','the kill','the kill',
  ];
  for (let i = 0; i < l.steps.length; i++) {
    const v = stripView({ steps: l.steps, index: i, state: 'lesson', title: l.title, chapters: l.chapters });
    assert.ok(v.count.startsWith(expected[i] + ' · '), `step ${i}: ${v.count}`);
  }
});

test('the end of the list is the end of the lesson, not a crash', () => {
  const l = lessons[0];
  assert.equal(stepAt(l.steps, l.steps.length), null);
  assert.equal(stepAt(l.steps, -1), null);
  assert.equal(cardsToOutline(null).length, 0);
  assert.deepEqual(cardsToOutline(l.steps[0]), l.steps[0].cards.map((c) => c.id));
});
