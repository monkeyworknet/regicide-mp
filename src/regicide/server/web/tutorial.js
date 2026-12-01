// The lesson player's pure half: no DOM, no fetch, so the node tests drive exactly the code
// the browser runs.
//
// The server owns the expect grammar (regicide/tutorial). A step arrives here already parsed
// — {seq, expect, why, kind, cards:[{id}]} — and this module only answers two questions: does
// the action the player just sent match the step they are on, and what does the strip say.
// Never parse `expect` here: two parsers over one file drift, and the drift shows up as a
// lesson that silently stops advancing.

import { t } from './i18n.js';

// Only the view lives here. The MATCH itself is server-side (regicide/tutorial.Matches):
// the server is the one party that knows which action the engine accepted, so judging in the
// browser as well would be a second implementation that can disagree — and did, in review.

// stepAt returns the step the player is on, or null when the lesson is finished.
export function stepAt(steps, index) {
  if (!Array.isArray(steps) || index < 0 || index >= steps.length) return null;
  return steps[index];
}

// cardsToOutline is the highlight the strip draws: the card ids the current step names.
//
// The outline is drawn as soon as the step ARMS, not after a button press. The operator hit the
// first version of this with three 5s in hand and a sentence that said "two 5s" — a lesson that
// makes a player guess at its own instruction is a bug, not a puzzle. The ids are exact because
// the suits are not interchangeable: a 5♠ shields and a 5♣ doubles.
export function cardsToOutline(step) {
  if (!step) return [];
  return (step.cards || []).map((c) => String(c.id || c));
}

// SUIT_MARKS are the strip's own glyphs, the same four the cards print.
export const SUIT_MARKS = { S: '♠', H: '♥', D: '♦', C: '♣' };

// cardLabel renders a card id as the player reads it on the face: "5♠", "10♥", "AS" → "A♠".
export function cardLabel(id) {
  const raw = String(id || '');
  if (raw.length < 2) return raw;
  const suit = SUIT_MARKS[raw.slice(-1)];
  if (!suit) return raw;
  return raw.slice(0, -1) + suit;
}

// cardsSentence names the step's cards in reading order, so the strip can say what it means
// instead of leaving the player to work out which of three 5s is the one.
export function cardsSentence(step) {
  const labels = cardsToOutline(step).map(cardLabel);
  if (labels.length === 0) return '';
  return labels.join(' ');
}

// strip is everything the strip renders, as data. The DOM code below it in app.js only
// positions what this returns, which is why the wording is testable.
//
// state is one of: 'lesson' (following the script), 'free' (the player left it),
// 'done' (every step matched).
// FOCUS_TARGETS maps a step's semantic focus token to the element that area lives in. The lesson
// file names an AREA ("tavern", "bill"), never a selector: a data file that knows the DOM breaks the
// day the DOM moves, and the server validates the token, not the selector.
export const FOCUS_TARGETS = {
  enemy: '#enemy-card',
  tavern: '#pile-tavern',
  discard: '#pile-discard',
  jesters: '#pile-jesters',
  hand: '#hand',
  actions: '#actionbar',
  bill: '#enemy-incoming',
};

export function focusSelector(token) {
  return FOCUS_TARGETS[String(token || '')] || '';
}

// stripView is the strip's whole state, as data. The operator's first bug (a step that said "a pair of
// 5s" while three 5s sat in hand) came from the strip deciding things at paint time; keeping it pure is
// what lets the tests pin it.
export function stripView({ steps, index, state, title, chapters }) {
  const total = Array.isArray(steps) ? steps.length : 0;
  if (state === 'done') {
    // The script is over but the game is not, and the player has to be able to come BACK to that choice:
    // the hand-over sheet can be dismissed with Esc, and latching it once lost "Watch a bot finish it"
    // for good. The strip keeps a way in.
    return {
      state,
      count: t('lesson.strip_complete'),
      title: title || '',
      line: t('lesson.strip_complete_line'),
      action: 'continue',
      back: false,
    };
  }
  if (state === 'free') {
    return {
      state,
      count: t('lesson.strip_free'),
      title: '',
      line: t('lesson.strip_free_line'),
      showMe: false,
      back: true,
    };
  }
  const step = stepAt(steps, index);
  if (!step) {
    return { state: 'done', count: t('lesson.strip_complete'), title: '', line: '', back: false, next: false };
  }
  // A tour or watch step is narration: it asks for one thing, Next. No cards chip, because it names
  // no cards, and no outline, because it wants no play.
  const tour = step.kind === 'tour' || step.kind === 'watch';
  const chapterName = Array.isArray(chapters) && chapters[step.chapter - 1] ? chapters[step.chapter - 1] : '';
  const parts = [];
  if (chapterName) parts.push(chapterName);
  parts.push(t('lesson.strip_step', { step: index + 1, total }));
  return {
    state: 'lesson',
    // 1-based for the player, and the count is of steps, not turns.
    count: parts.join(' · '),
    // The cards this step names, so the sentence never has to be decoded: "5♠ 5♣".
    cards: tour ? '' : cardsSentence(step),
    title: '',
    line: step.why || step.expect || '',
    tour,
    next: tour,
    focus: step.focus || '',
    back: false,
  };
}
