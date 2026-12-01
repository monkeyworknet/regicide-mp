import { t } from './i18n.js';

// Pure formatting helpers. They live in their own module so the browser and the
// node unit tests use exactly the same code (no build step, no DOM).

// formatDuration renders a run length as m:ss (or h:mm:ss past an hour).
export function formatDuration(totalSeconds) {
  const s0 = Math.max(0, Math.round(Number(totalSeconds) || 0));
  const h = Math.floor(s0 / 3600);
  const m = Math.floor((s0 % 3600) / 60);
  const sec = s0 % 60;
  if (h > 0) return `${h}:${String(m).padStart(2, '0')}:${String(sec).padStart(2, '0')}`;
  return `${m}:${String(sec).padStart(2, '0')}`;
}

// discardValueOf is what a card pays with in step 4. The server sends the value
// per card; the client never derives a rule of its own.
export function discardValueOf(card) {
  if (!card) return 0;
  return card.discardValue ?? card.value ?? 0;
}

// paymentLeft is how much of the enemy attack is still owed.
export function paymentLeft(state) {
  if (!state) return 0;
  return Math.max(0, (state.step4Required || 0) - (state.step4Paid || 0));
}

// paymentAfter is what stays owed once the picked cards are forfeited.
export function paymentAfter(state, cards) {
  const paid = (cards || []).reduce((n, c) => n + discardValueOf(c), 0);
  return Math.max(0, paymentLeft(state) - paid);
}

// The four suit powers, in the order the legend lists them. Modern cards have a
// blank middle, so a phone prints the word itself on the face; the legend and the
// phone face must never drift apart.
export const SUIT_POWERS = [['spades', 'shield'], ['hearts', 'shuffle'], ['diamonds', 'draw'], ['clubs', '×2']];

// One short line per suit, printed on a phone face instead of the full sentence.
// "9C / Clubs double damage" is readable at 58 px; the full text is one long-press
// away, and the exact rule stays on the zoom sheet. The keys are looked up per card,
// because a card face is drawn long after the locale was picked.
const SUIT_SHORT_KEYS = {
  spades: 'card.power_spades',
  hearts: 'card.power_hearts',
  diamonds: 'card.power_diamonds',
  clubs: 'card.power_clubs',
};

export function suitShort(suit) {
  const key = SUIT_SHORT_KEYS[suit];
  return typeof key === 'string' ? t(key) : '';
}

// paySelection lets a player discard several cards at once in step 4. The engine
// accepts a batch as long as no card is repeated, and — without over-paying — no
// card but the last reaches the total. This is the same rule, in card values, so the
// button can say what will happen before the server is asked.
export function paySelectionValid(left, values, allowOverpay = false) {
  if (!Array.isArray(values) || values.length === 0) return false;
  if (values.some((v) => !Number.isFinite(v) || v < 0)) return false;
  if (allowOverpay) return true;
  let paid = 0;
  for (let i = 0; i < values.length - 1; i += 1) {
    paid += values[i];
    if (paid >= left) return false; // that card already covers the attack
  }
  return true;
}

// paySelectionAfter is what the batch leaves owed: zero means the turn ends.
export function paySelectionAfter(left, values) {
  const total = values.reduce((sum, v) => sum + v, 0);
  return Math.max(0, left - total);
}

// attributeSeats answers "who did that?" for every line of a co-op log.
//
// Only some events carry a seat: a play does, but a diamond draw, a spades shield or
// an attack resolved do not, because they are consequences of the play rather than
// separate actions. A table still reads them as that player's doing, so each line is
// attributed to the seat that acted most recently in its turn.
// statsRows shapes the account sheet's five rows (ADR-016). Medals are a solo figure and only on wins, so
// every other row prints a dash: a zero would read as "you had none" instead of "not counted here".
// The first column is a catalogue key, not the label, so the row is named when it is drawn.
const STATS_ROWS = [
  ['account.row_solo', 'solo'],
  ['account.row_two_players', 'twoP'],
  ['account.row_three_players', 'threeP'],
  ['account.row_four_players', 'fourP'],
  ['account.row_other', 'other'],
];

export function statsRows(stats) {
  return STATS_ROWS.map(([labelKey, key]) => {
    const r = (stats && stats[key]) || {};
    const dash = (v) => (v === '-' ? '-' : String(v ?? 0));
    return {
      label: t(labelKey),
      key,
      games: Number(r.games || 0),
      wins: Number(r.wins || 0),
      losses: Number(r.losses || 0),
      gold: dash(r.gold),
      silver: dash(r.silver),
      bronze: dash(r.bronze),
    };
  });
}

export function attributeSeats(log) {
  const out = [];
  let actor = null;
  for (const ev of log || []) {
    if (!ev) {
      out.push(null);
      continue;
    }
    // turn_end names the seat that is about to act, not the one that just did.
    if (typeof ev.seat === 'number' && ev.type !== 'turn_end' && ev.type !== 'draw') {
      actor = ev.seat;
    }
    // A diamond draw names the seat that received the cards. That seat is the
    // subject of the draw line, but it must NOT become the actor for the lines
    // that follow: a draw round-robin ends on the last seat, which used to colour
    // the next player's shield and the royal's defeat with the wrong dot.
    out.push(ev.type === 'turn_end' ? null : ev.type === 'draw' && typeof ev.seat === 'number' ? ev.seat : actor);
  }
  return out;
}

// SEAT_COLOURS is the seat colour order the whole co-op UI uses: rail, orbs, log.
export const SEAT_COLOURS = ['red', 'blue', 'green', 'black'];

// seatColour is the colour name for a seat index, or '' when there is no seat.
export function seatColour(seat) {
  if (typeof seat !== 'number' || seat < 0 || seat >= SEAT_COLOURS.length) return '';
  return SEAT_COLOURS[seat];
}

// bubbleFor turns the newest log entry for a seat into a one-line report the seat rail
// can show beside that player's name: "Attacked with 9♠", "Defended with 8♣ and 7♥".
//
// It reads the log *backwards* from index i because a payment is recorded card by card
// (one suffer event each): the bubble wants the whole batch, not its last card. The
// actor of each event comes from attributeSeats, so a draw or a shield is credited to
// the seat that played the card.
const BUBBLE_TYPES = new Set(['play', 'suffer', 'yield', 'jester_flip', 'choose_next_seat']);

export function bubbleFor(log, actors, i) {
  if (!log || i < 0 || i >= log.length) return null;
  const ev = log[i];
  if (!ev || !BUBBLE_TYPES.has(ev.type)) return null;
  const seat = actors[i];
  if (typeof seat !== 'number') return null;

  if (ev.type === 'suffer') {
    // Walk back over the whole payment: same seat, consecutive suffer events.
    const cards = [];
    let j = i;
    while (j >= 0 && log[j].type === 'suffer' && actors[j] === seat) {
      cards.unshift(...(log[j].cards || []));
      j -= 1;
    }
    if (cards.length === 0) return null;
    return { seat, text: t('board.bubble_defended'), cards, detail: '' };
  }
  if (ev.type === 'play') {
    const cards = ev.cards || [];
    if (cards.length === 0) return null;
    // A Jester deals no damage: it cancels immunity and hands the turn on.
    if (ev.note && ev.note.includes('jester')) {
      return { seat, text: t('board.bubble_cancelled'), cards, detail: 'jester' };
    }
    return {
      seat,
      text: t('board.bubble_attacked'),
      cards,
      // One card prints its own value; a combo needs the total it added up to.
      detail: cards.length > 1 && ev.amount ? String(ev.amount) : '',
    };
  }
  if (ev.type === 'yield') return { seat, text: t('board.bubble_yielded'), cards: [], detail: '' };
  if (ev.type === 'jester_flip') return { seat, text: t('board.bubble_jester'), cards: [], detail: '' };
  if (ev.type === 'choose_next_seat') {
    return { seat, text: t('board.bubble_chose_next'), cards: [], detail: '' };
  }
  return null;
}

// seatBubbles collects the bubble that is current for each seat. Newest event wins, so
// a player who has acted since still shows their latest action.
export function seatBubbles(log) {
  const out = new Map();
  const actors = attributeSeats(log);
  for (let i = (log || []).length - 1; i >= 0; i -= 1) {
    const bubble = bubbleFor(log, actors, i);
    if (!bubble || out.has(bubble.seat)) continue;
    out.set(bubble.seat, { ...bubble, key: bubbleKey(log[i]) });
  }
  return out;
}

// REVEAL_TIMING is the whole of a reveal's choreography, in one place. The server mirrors
// these numbers (server/room_reveal.go) because it paces the bots, and the two sides are
// held together by a shared fixture, not by a comment: src/test/data/reveal-budget.json is
// read by TestRevealBudget and by the node test below. D-98: a play panel is shorter, a
// multi-card play staggers one face at a time, and the panel where a royal is defeated
// exactly holds 300 ms longer — the beat the lesson is about (docs/DECISIONS.md ADR-017).
export const REVEAL_TIMING = Object.freeze({
  hold: 1100,      // a play or payment panel, before the cards leave
  stagger: 80,     // extra faces in a multi-card play, one flip each
  fly: 420,        // the cards travelling to their pile
  tail: 40,        // teardown after the fly
  royalHold: 1000, // a defeat or an arrival: news, held in place
  royalFade: 260,  // its fade-out
  exactHold: 300,  // added to the panel where a royal falls exactly
  stillHold: 1000, // reduced motion: a flat hold, no stagger, a fade
});

// revealTiming answers how long this panel holds, how far apart its faces stagger, and
// how long it takes to clear. `mode` says which exit the panel uses: a play flies its
// cards to the pile, a royal panel fades where it is.
export function revealTiming(item, { still = false } = {}) {
  const timing = REVEAL_TIMING;
  const royal = Boolean(item && item.royal);
  const faces = Array.isArray(item && item.cards) ? item.cards.length : 0;
  if (still) {
    return { mode: 'fade', hold: timing.stillHold, stagger: 0, fly: 0, fade: timing.royalFade, total: timing.stillHold + timing.royalFade };
  }
  if (royal) {
    const hold = timing.royalHold + (item.exact ? timing.exactHold : 0);
    return { mode: 'fade', hold, stagger: 0, fly: 0, fade: timing.royalFade, total: hold + timing.royalFade };
  }
  const stagger = faces > 1 ? timing.stagger : 0;
  const spread = Math.max(0, faces - 1) * stagger;
  return { mode: 'fly', hold: timing.hold, stagger, fly: timing.fly, fade: 0, total: timing.hold + spread + timing.fly + timing.tail };
}

// revealsFor turns the events of one action into the table reveals, in the order the
// table should hear them: "Edith attacked with 7♠ A♥", then — when the blow lands —
// "Jack of Spades is Defeated" and "Jack of Hearts enters the fight".
//
// A play is one event; a payment is one `suffer` event per card, so the whole batch is
// gathered. Every card of a multi-card play is shown at once. The royal items carry no
// seat: a defeat is the table's news, not the striker's.
//
// The caller passes the events of ONE action (the fresh suffix of the log); feeding it
// the whole 40-event window would replay the game.
export function revealsFor(log, actors) {
  const out = [];
  if (!Array.isArray(log) || log.length === 0) return out;
  for (let i = 0; i < log.length; i += 1) {
    const ev = log[i];
    if (!ev) continue;
    if (ev.type === 'play') {
      const seat = typeof ev.seat === 'number' ? ev.seat : actors[i];
      const cards = Array.isArray(ev.cards) ? ev.cards.slice() : [];
      if (typeof seat !== 'number' || cards.length === 0) continue;
      const jester = cards.some((id) => /^j[12]$/i.test(String(id))) || /jester/i.test(ev.note || '');
      out.push({ kind: jester ? 'jester' : 'attack', seat, cards });
      continue;
    }
    if (ev.type === 'suffer') {
      const seat = actors[i];
      const cards = [];
      let j = i;
      while (j < log.length && log[j] && log[j].type === 'suffer' && actors[j] === seat) {
        cards.push(...(log[j].cards || []));
        j += 1;
      }
      i = j - 1;
      if (typeof seat !== 'number' || cards.length === 0) continue;
      out.push({ kind: 'defend', seat, cards });
      continue;
    }
    if (ev.type === 'defeat' && Array.isArray(ev.cards) && ev.cards.length > 0) {
      // The engine says "exact" on the defeat event itself (transition.go). That flag is
      // what gives the killing blow its longer hold; dropping it here was why the beat
      // could not be built without touching the engine.
      out.push({ kind: 'defeat', seat: null, cards: [ev.cards[0]], royal: true, exact: /(^|\s)exact(\s|$)/.test(String(ev.note || '')) });
      continue;
    }
    if (ev.type === 'enemy_reveal' && Array.isArray(ev.cards) && ev.cards.length > 0) {
      out.push({ kind: 'enter', seat: null, cards: [ev.cards[0]], royal: true });
    }
  }
  return out;
}

// royalName is the fallback name of a royal when the card text has not loaded yet:
// "JS" -> "Jack of Spades". Only the twelve royals have a name here; anything else
// keeps its id, because a reveal must never print "undefined".
const ROYAL_RANK = { J: 'Jack', Q: 'Queen', K: 'King' };
const SUIT_NAME = { C: 'Clubs', D: 'Diamonds', H: 'Hearts', S: 'Spades' };

export function royalName(id) {
  const text = String(id || '');
  const rank = ROYAL_RANK[text.charAt(0).toUpperCase()];
  const suit = SUIT_NAME[text.charAt(text.length - 1).toUpperCase()];
  return rank && suit ? `${rank} of ${suit}` : text;
}

// ROYAL_HEALTH is what a royal takes before it falls, from the engine's own table
// (engine/card.go EnemyStats): a Jack is 20, a Queen 30, a King 40.
const ROYAL_HEALTH = { J: 20, Q: 30, K: 40 };

// royalHealth is a royal's starting health, or 0 for a card that is not one: a card the
// engine never fights can never be read as "left at 0".
export function royalHealth(id) {
  return ROYAL_HEALTH[String(id || '').charAt(0).toUpperCase()] || 0;
}

// royalImmunityMark is the royal's own "my power is disabled" signal (B11).
//
// The mark means one thing everywhere on the board: THIS POWER IS DISABLED. While a royal's
// immunity holds, the disabled powers are the player's matching suit, and the hand cards carry
// the mark; the royal's own power is working, so it wears nothing. When a Jester breaks the
// immunity the hand marks come off (blockedSuit goes null) and the royal's power becomes the
// disabled one, so the mark moves onto the royal. Operator correction, 2026-12-01: the first
// build had this backwards, marking the royal while the immunity was working.
export function royalImmunityMark(state) {
  const enemy = state && state.enemy;
  const suit = enemy && enemy.suit && enemy.suit !== 'none' ? enemy.suit : null;
  if (!suit) return { present: false, broken: false, title: '' };
  if (!state.immunityCancelled) return { present: false, broken: false, title: '' };
  return {
    present: true,
    broken: true,
    title: t('board.immunity_disabled', { suit }),
  };
}

// bubbleKey identifies an event well enough to know the bubble is the same one after a
// poll re-render, so its lifetime is not restarted every 1.5 seconds.
export function bubbleKey(ev) {
  if (!ev) return '';
  return [ev.turn, ev.type, (ev.cards || []).join('+'), ev.amount || 0, ev.seat || 0].join('|');
}

// historyCard renders a card id as "5♠" for the history list.
const CARD_SUIT_SYMBOL = { C: '♣', D: '♦', H: '♥', S: '♠' };

function historyCard(id) {
  const text = String(id);
  const suit = CARD_SUIT_SYMBOL[text.slice(-1)];
  return suit ? `${text.slice(0, -1)}${suit}` : text;
}

// historySeat names a seat from the public player list; a missing row still reads.
export function historySeat(state, seat) {
  const row = ((state && state.players) || []).find((p) => p.seat === seat);
  return (row && row.name) || t('replay.seat_name', { seat: seat + 1 });
}

// ACTION_START names the events that begin one of a player's own actions in the log: a
// play, a payment (one suffer event per card, so a run of them is one batch), a yield, a
// Jester flip, and the Jester's seat choice. Everything else an action produces — its
// draws, its shield, its damage, the royal falling — belongs to the action before it.
const ACTION_START = new Set(['play', 'suffer', 'yield', 'jester_flip', 'choose_next_seat']);

// handOffNotes annotates a log with the cooperative moment A7 is about: a play that left
// the royal alive and the very next action finishing it. "The very next action" is the
// strict definition — a payment, a yield or a seat choice in between is not a hand-off,
// and neither is the same seat finishing its own blow. The loose reading (any later
// action) describes ordinary play: cmd/legible measures 18.5 of those a game against
// 1.92 at this definition, so the moment is worth a line and the noise is not.
//
// The royal's health comes from its reveal and the damage from each `damage` event, never
// from a play's own `amount`: clubs double the damage (2C is 2 attack and 4 damage), so a
// play's amount overstates the health left on the royal.
//
// The seat names and the bot flags come from the room snapshot the caller passes, because
// "the bot declined the kill" is what the line is for. The result is a Map keyed by the
// play event it explains: the drawer renders the log minus some events, and an index into
// the log would not survive that.
export function handOffNotes(log, room) {
  const notes = new Map();
  if (!Array.isArray(log) || log.length === 0) return notes;
  const seats = (room && room.seats) || [];
  const who = (seat) => {
    const row = seats.find((x) => x && x.seat === seat);
    return { name: (row && row.name) || t('replay.seat_name', { seat: seat + 1 }), bot: Boolean(row && row.bot) };
  };

  // Pass 1: group the events into actions, carrying the royal's running health.
  const actions = [];
  let current = null;
  let royal = '';
  let health = 0;
  let dealt = 0;
  for (let i = 0; i < log.length; i += 1) {
    const ev = log[i];
    if (!ev) continue;
    const continues = current && (!ACTION_START.has(ev.type) ||
      (ev.type === 'suffer' && current.type === 'suffer' && current.seat === ev.seat));
    if (!continues) {
      // `event` is the action's first event: for a play that is the play itself, which is
      // what a note is keyed on.
      current = { type: ev.type, seat: typeof ev.seat === 'number' ? ev.seat : null, event: ev, royal: '', left: 0, defeated: '' };
      actions.push(current);
    }
    if (ev.type === 'enemy_reveal' && Array.isArray(ev.cards) && ev.cards.length > 0) {
      royal = ev.cards[0];
      health = royalHealth(royal);
      dealt = 0;
    }
    if (ev.type === 'damage') dealt += Number(ev.amount) || 0;
    if (ev.type === 'defeat' && Array.isArray(ev.cards) && ev.cards.length > 0) current.defeated = ev.cards[0];
    current.royal = royal;
    current.left = health - dealt;
  }

  // Pass 2: a play that left the royal alive, finished by the action right after it.
  for (let i = 0; i + 1 < actions.length; i += 1) {
    const a = actions[i];
    if (a.type !== 'play' || a.defeated || !a.royal || a.left <= 0) continue;
    const next = actions[i + 1];
    if (next.defeated !== a.royal || next.seat === a.seat) continue;
    const killer = who(next.seat);
    // The bot tag rides on the killer's name rather than being appended to the line: it
    // is a fact about the person, and a translator keeps it beside the name.
    const killerName = killer.bot ? t('history.hand_off_bot', { name: killer.name }) : killer.name;
    notes.set(a.event, {
      royal: a.royal,
      left: a.left,
      note: `total ${a.left}`,
      killer: next.seat,
      bot: killer.bot,
      text: t('history.hand_off', { royal: royalName(a.royal), left: a.left, killer: killerName }),
    });
  }
  return notes;
}

// historyEntry is the history line for one log event: what happened, and the impact a
// player can act on. It is pure — no DOM, no module state — so the copy is testable
// (T1.4). The caller decides how to draw it.
export function historyEntry(ev, s) {
  const cards = (ev.cards || []).map(historyCard).join(' ');
  switch (ev.type) {
    case 'setup':
      return { text: t('history.setup'), impact: ev.note || '' };
    case 'enemy_reveal':
      return { text: t('history.enemy_reveal'), cards: ev.cards, impact: '' };
    case 'play': {
      // A Jester is played alone and has no attack; the log used to print
      // "undefined attack" when the event carried no amount (campaign A3).
      const jester = Array.isArray(ev.cards) && ev.cards.some((id) => /^j[12]$/i.test(String(id)));
      return {
        text: t('history.play'),
        cards: ev.cards,
        impact: ev.note ? ev.note : jester ? t('history.play_jester') : t('history.play_attack', { amount: Number(ev.amount) || 0 }),
      };
    }
    case 'hearts': {
      // The engine records how many cards actually went back, and the attack value it
      // asked for: a 5♥ with only three cards in the discard returns three, not five.
      const asked = Number(String(ev.note || '').replace(/[^0-9]/g, '')) || 0;
      const back = ev.amount || 0;
      const fewer = asked > back;
      return {
        text: cards ? t('history.hearts_with', { cards }) : t('history.hearts'),
        impact: t('history.hearts_impact', { back, s: back === 1 ? '' : 's' }) +
          (fewer ? t('history.hearts_short', { asked }) : ''),
      };
    }
    case 'draw': {
      const who = (s.numPlayers || 1) > 1 && typeof ev.seat === 'number' ? historySeat(s, ev.seat) : '';
      return who
        ? { text: t('history.draw_who', { who, amount: ev.amount, s: ev.amount === 1 ? '' : 's' }), impact: '' }
        : { text: t('history.draw_self'), impact: t('history.draw_impact', { amount: ev.amount, s: ev.amount === 1 ? '' : 's' }) };
    }
    case 'shield':
      return { text: t('history.shield'), impact: t('history.shield_impact', { amount: ev.amount }) };
    case 'damage':
      return { text: t('history.damage'), impact: `${ev.amount}${ev.note ? ` (${ev.note})` : ''}` };
    case 'defeat': {
      const base = ev.note === 'exact' ? t('history.defeat_exact') : t('history.defeat_normal');
      // The rulebook is explicit: the killer skips step 4 and faces the next royal.
      // Say so, because a repeated turn reads as a bug when it is not explained.
      const next = s.rules && s.rules.passOnDefeat
        ? t('history.defeat_pass')
        : t('history.defeat_same');
      return { text: t('history.defeat'), cards: ev.cards, impact: base + next };
    }
    case 'recruit':
      return { text: t('history.recruit'), cards: ev.cards, impact: t('history.recruit_impact') };
    case 'suffer':
      return { text: t('history.suffer'), cards: ev.cards, impact: `${ev.amount ? t('history.suffer_value', { amount: ev.amount }) : ''}${ev.note || ''}` };
    case 'enemy_attack':
      if (ev.note === 'defended') return { text: t('history.attack_survived'), impact: t('history.paid', { amount: ev.amount }) };
      if (ev.amount) return { text: t('history.attack_survived'), impact: t('history.paid', { amount: ev.amount }) };
      return { text: t('history.attack_resolved'), impact: t('history.no_damage') };
    case 'jester_flip':
      return { text: t('history.jester_flip'), impact: t('history.jester_flip_impact', { amount: ev.amount }) };
    case 'yield':
      return { text: t('history.yield'), impact: '' };
    case 'choose_next_seat':
      // The Jester's whole point is who goes next; "seat chosen" told the reader
      // nothing (playtest 4, note 7).
      return { text: t('history.choose_next', { seat: historySeat(s, ev.amount) }), impact: '' };
    case 'win':
      return { text: t('history.win'), impact: s.tier ? t('history.win_impact', { tier: s.tier }) : '' };
    case 'lose':
      return { text: t('history.lose'), impact: s.lostReason === 'cannot_defend' ? t('history.lose_cannot') : t('history.lose_no_cards') };
    case 'tier':
      return { text: t('history.tier'), impact: ev.note || '' };
    default:
      return ev.note ? { text: ev.type.replace(/_/g, ' '), impact: ev.note } : null;
  }
}

// historyRowParts splits a history line into the runs the drawer appends, in order:
// {text} for words and {cards} for the chips that fill the placeholder. The words in
// front of a placeholder are their own run, so the drawer draws them before the cards;
// drawing a row may only add to it, never replace it (T1.6: the cards were drawn with
// replaceChildren and a play row read "10♥ 10 attack" with no "Played"). A second
// placeholder keeps its words but does not append the chips again.
export function historyRowParts(entry) {
  const text = String((entry && entry.text) || '');
  if (!entry || !Array.isArray(entry.cards) || entry.cards.length === 0) {
    return text ? [{ text }] : [];
  }
  const parts = [];
  let placed = false;
  text.split('{cards}').forEach((part, i) => {
    if (i > 0 && !placed) {
      parts.push({ cards: entry.cards });
      placed = true;
    }
    if (part) parts.push({ text: part });
  });
  return parts;
}

// matchAwards is the multiplayer result board: who did the most of each thing the
// table can observe. Damage and defeats are consequences without a seat, so they use
// attributeSeats' actor; draws name their recipient; a Jester is a card in a play.
export function matchAwards(log, seats) {
  const n = Math.max(1, Number(seats) || 1);
  const damage = new Array(n).fill(0);
  const drawn = new Array(n).fill(0);
  const slain = new Array(n).fill(0);
  const jesters = new Array(n).fill(0);
  const actors = attributeSeats(log);
  const at = (seat) => Number.isInteger(seat) && seat >= 0 && seat < n;
  for (let i = 0; i < (log || []).length; i += 1) {
    const ev = log[i];
    if (!ev) continue;
    if (ev.type === 'damage' && at(actors[i])) damage[actors[i]] += Number(ev.amount) || 0;
    if (ev.type === 'defeat' && at(actors[i])) slain[actors[i]] += 1;
    if (ev.type === 'draw') {
      const seat = at(ev.seat) ? ev.seat : actors[i];
      if (at(seat)) drawn[seat] += Number(ev.amount) || 0;
    }
    if (ev.type === 'play' && at(ev.seat)) {
      for (const id of ev.cards || []) {
        if (/^j[12]$/i.test(String(id))) jesters[ev.seat] += 1;
      }
    }
  }
  const award = (key, label, values) => {
    const amount = Math.max(...values);
    const winners = amount > 0 ? values.flatMap((v, seat) => (v === amount ? [seat] : [])) : [];
    return { key, label, amount, seats: winners };
  };
  return [
    award('damage', t('end.award_damage'), damage),
    award('drawn', t('end.award_drawn'), drawn),
    award('slain', t('end.award_slain'), slain),
    award('jesters', t('end.award_jesters'), jesters),
  ];
}

export function yieldIsForced(legal) {
  return Array.isArray(legal) && legal.length > 0 && legal.every((a) => a && a.type === "yield");
}
