// Screen copy. The menu tagline and the victory title are pulled at random from
// fixed pools (a Minecraft-style rotating line), so the same screen does not say
// the same thing every run. Loss and win-detail lines are fixed templates: they
// carry numbers, and a number that changes wording is a number nobody trusts.
//
// Pure module: no DOM, no globals, so the node unit tests exercise exactly the
// strings the browser renders. A line is read from the catalogue when it is drawn —
// the pools below are functions, not arrays — because a locale picked in the
// settings sheet has to reach the next render, not the next reload.

import { t } from './i18n.js';
import { discardValueOf } from './format.js';

// Menu pools. The setup screen draws one headline and one lede independently every
// time it is shown.
const HEADLINE_KEYS = [
  'voice.headline_1',
  'voice.headline_2',
  'voice.headline_3',
  'voice.headline_4',
  'voice.headline_5',
  'voice.headline_6',
];

const LEDE_KEYS = [
  'voice.lede_1',
  'voice.lede_2',
  'voice.lede_3',
  'voice.lede_4',
  'voice.lede_5',
];

export function headlines() {
  return HEADLINE_KEYS.map((key) => t(key));
}

export function ledes() {
  return LEDE_KEYS.map((key) => t(key));
}

// Victory titles. Shown above the tier line ("GOLD VICTORY"), so none of them
// may contain the word victory. Both result headings are drawn once per game.
const VICTORY_KEYS = [
  'voice.victory_1',
  'voice.victory_2',
  'voice.victory_3',
  'voice.victory_4',
  'voice.victory_5',
];

// Loss headings. Same register as the victory titles. Every line has to be true
// of BOTH loss reasons (the hand could not cover the attack, and the hand was
// empty at the start of a turn), because the heading does not know which one it
// is captioning — the line underneath it does.
const LOSS_KEYS = [
  'voice.loss_1',
  'voice.loss_2',
  'voice.loss_3',
  'voice.loss_4',
  'voice.loss_5',
];

export function victories() {
  return VICTORY_KEYS.map((key) => t(key));
}

export function losses() {
  return LOSS_KEYS.map((key) => t(key));
}

// noAnswer is the loss line used when the hand ran out instead of the cards
// being short: there is no shortfall to quote, because the player never got to
// step 4 with a hand at all. A function rather than a value, because endsheet.js
// compares a defeatLine result against it and the sentence follows the catalogue.
export function noAnswer() {
  return t('voice.no_answer');
}

const NUMBER_WORDS = [
  'no', 'one', 'two', 'three', 'four', 'five', 'six', 'seven', 'eight', 'nine', 'ten',
  'eleven', 'twelve', 'thirteen', 'fourteen', 'fifteen', 'sixteen', 'seventeen', 'eighteen',
  'nineteen', 'twenty',
];

// word renders 0-20 as a word ("nine"), and anything larger as digits. The pools
// above are written as prose, so the numbers in the result lines read as prose.
// The words themselves stay English: a locale's own number words are a runtime
// question (which is also why a count is not a `{count}` here).
export function word(n) {
  const i = Math.max(0, Math.round(Number(n) || 0));
  return i < NUMBER_WORDS.length ? NUMBER_WORDS[i] : String(i);
}

// pickLine draws one entry from a pool. `rand` is injectable so tests are exact;
// an empty pool returns '' rather than crashing a screen.
export function pickLine(pool, rand = Math.random) {
  if (!Array.isArray(pool) || pool.length === 0) return '';
  const at = Math.floor(Math.max(0, Math.min(0.999999, Number(rand()) || 0)) * pool.length);
  return pool[at];
}

// resultHeading draws the heading for a finished game. Callers memoise it: it
// is drawn once per game, so a re-render cannot change the heading under the
// player's eyes.
export function resultHeading(won, rand = Math.random) {
  return pickLine(won ? victories() : losses(), rand);
}

// jestersSpent is "Two Jesters" / "One Jester" / "No Jesters". Capitalised
// because it opens the second sentence of each won line. Zero, one and two are
// their own entries rather than plural categories: English spells them as words
// and prints digits from three, and a `{count}` would print "1 Jester".
function jestersSpent(used) {
  const n = Math.max(0, Math.round(Number(used) || 0));
  if (n > 2) return t('voice.jesters_many', { count: n });
  if (n === 2) return t('voice.jesters_two');
  if (n === 1) return t('voice.jesters_one');
  return t('voice.jesters_none');
}

// wonLine is the fixed victory detail: turns taken and Jesters. Solo Jesters are the
// two flips; in co-op a Jester is a card, so the caller passes how many were played.
// The verb is part of the key, not a placeholder, so a translator writes the whole
// line: "spent" and "played" are not one word in every language.
export function wonLine(state, opts = {}) {
  const turns = Math.max(0, Math.round(Number(state && state.turnNo) || 0));
  const coop = Boolean(opts.coop);
  const used = Math.max(0, Math.round(Number(coop ? opts.jesters : state && state.jestersUsed) || 0));
  return t(coop ? 'voice.won_played' : 'voice.won_spent', { count: turns, jesters: jestersSpent(used) });
}

// defeatLine answers "by how much". A cannot_defend loss only happens when the
// hand cannot cover the attack, so the shortfall is the attack still owed minus
// everything left in hand; it is quoted, not described.
export function defeatLine(state) {
  if (!state) return noAnswer();
  if (state.lostReason !== 'cannot_defend') return noAnswer();
  const owed = Math.max(0, (state.step4Required || 0) - (state.step4Paid || 0));
  const inHand = (state.hand || []).reduce((n, c) => n + discardValueOf(c), 0);
  const short = owed - inHand;
  // A cannot_defend state always leaves a real shortfall; if a future rule change
  // makes that untrue, say nothing rather than print "Short by no".
  return short > 0 ? t('voice.short_by', { short: word(short) }) : noAnswer();
}

// ---------------------------------------------------------------- board news
// The board says what changed (A5.3). Two functions, both pure, both fed by the
// boardFacts snapshot app.js builds: `turnLine` is the sentence about the turn —
// printed by the co-op banner and announced by the live region, one spelling — and
// `boardNews` is what the live region adds after a render, or '' when the board has
// nothing new to say.

// turnLine is what the board says about the turn: whose it is and what it asks for.
// `f` is a boardFacts snapshot (see app.js).
//
// Your own turn is four whole lines rather than one line plus spliced clauses: the
// comma in "…, flip a Jester, or yield" and its absence in "… or yield" are part of
// the sentence, and a spoken line is where that comma is heard.
export function turnLine(f) {
  if (!f) return '';
  if (f.won) return t('voice.turn_won');
  if (f.lost) return f.lostNote ? t('voice.turn_lost_note', { note: f.lostNote }) : t('voice.turn_lost');
  if (f.waiting) return t('voice.turn_waiting', { name: f.waiting });
  // Someone else's turn, seen from this chair: the banner is in their colour and the
  // sentence is about them, never "your turn" (that is the bug a shared line invites).
  if (!f.mine) return f.paying ? t('voice.turn_other_paying', { name: f.who }) : t('board.watching', { name: f.who });
  if (f.paying) return t('voice.turn_pay');
  if (f.canFlip && f.canYield) return t('voice.turn_mine_flip_yield');
  if (f.canFlip) return t('voice.turn_mine_flip');
  if (f.canYield) return t('voice.turn_mine_yield');
  return t('voice.turn_mine');
}

// boardNews is the announcement for a board render, given the facts the last render
// announced (`prev`, null on the first frame of a deal) and the facts on screen now.
//
// Four facts are the board's own news: whose turn it is, what is left of the royal,
// what its attack still lands, and the end of the game. One sentence per render, and no
// sentence at all when nothing moved — a repeated render is not a change, which is the
// #6 defect in its general form.
//
// The royal's arrival and its fall are deliberately NOT here. They already speak
// through the same region from the reveal channel, with the panel's timing, and a
// second voice for them would say the same thing twice.
//
export function boardNews(prev, next) {
  if (!prev || !next) return '';
  // A count that restarts, or a finished game that goes live again, is another deal:
  // it is not news about this board, and announcing the difference would describe a
  // table the player has already left.
  if (next.turnNo < prev.turnNo) return '';
  if ((prev.won || prev.lost) && !(next.won || next.lost)) return '';
  const parts = [];
  const over = next.won || next.lost;
  if (over) {
    if (!(prev.won || prev.lost)) parts.push(turnLine(next));
  } else if (next.turnNo !== prev.turnNo || next.seat !== prev.seat) {
    parts.push(turnLine(next));
  }
  // Same royal on the table: the two numbers beside it are this board's state. A new
  // royal resets both, and its arrival is the reveal channel's sentence.
  if (next.royal && next.royal === prev.royal) {
    const health = next.left !== prev.left;
    // The attack is only worth a sentence when the royal did not change with it: its
    // base is the same, so what moved is what is left after the shield — the number
    // the loss is about, said as an outcome rather than as a bare count.
    const attack = next.base === prev.base && next.landing !== prev.landing;
    // A spade moves both at once (damage in, shield up), so the two facts share one
    // sentence and the royal is named once.
    if (health && attack) {
      parts.push(t('voice.royal_health_attack', {
        royal: next.royal, left: next.left, total: next.total, landing: next.landing, base: next.base,
      }));
    } else if (health) {
      parts.push(t('voice.royal_health', { royal: next.royal, left: next.left, total: next.total }));
    } else if (attack) {
      parts.push(t('voice.royal_attack', { royal: next.royal, base: next.base, landing: next.landing }));
    }
  }
  return parts.join('. ');
}
