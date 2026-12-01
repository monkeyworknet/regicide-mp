package server

import (
	"strings"
	"time"

	"regicide/engine"
)

// The table reveal the browser plays for one action. These mirror web/format.js's
// REVEAL_TIMING (hold, stagger, fly, tail; royalHold and royalFade; exactHold). They are
// duplicated here on purpose: the server paces the bots, and it must not read the
// client's DOM to learn how long a panel lasts. They are not held by a comment — the
// shared fixture src/test/data/reveal-budget.json is summed by TestRevealBudget and by a
// node test, so a drift in either language is a red test.
// D-98 (ADR-017): a play panel is 1.56 s, a royal panel 1.26 s, a panel that flies its
// cards staggers one face per 80 ms, and the panel where a royal is defeated exactly
// holds 300 ms longer. Still mode is shorter on the client, which is the safe direction:
// the server budgets the animated duration, so it never lets a bot act early.
const (
	revealHold    = 1100 * time.Millisecond
	revealFly     = 420 * time.Millisecond
	revealTail    = 40 * time.Millisecond
	revealStagger = 80 * time.Millisecond
	royalHold     = 1000 * time.Millisecond
	royalFade     = 260 * time.Millisecond
	exactHold     = 300 * time.Millisecond
	revealPanel   = revealHold + revealFly + revealTail
	royalPanel    = royalHold + royalFade
)

// maxRevealBudget bounds one action's hold. The longest real action is a play that
// defeats a royal and reveals the next one: play 1.56 s + exact defeat 1.56 s + entry
// 1.26 s = 4.38 s. Eight seconds leaves room for a longer panel and still stops a
// malformed log from stalling a bot game.
const maxRevealBudget = 8 * time.Second

// isExactNote reads the engine's own word for a killing blow (transition.go exactNote).
func isExactNote(note string) bool {
	for _, f := range strings.Fields(note) {
		if f == "exact" {
			return true
		}
	}
	return false
}

// revealBudget is how long the reveal for this event batch stays on the screen. It
// counts panels the way web/format.js `revealsFor()` does, because the gate must match
// what a player is shown rather than the number of events: a payment of three cards is
// one panel, and a Jester play is one panel with a different word.
// solo says the table has one seat, which changes which panels exist: a solo browser
// shows royal news only (a played card already left its own hand and nobody else is
// watching), so a play or payment panel is dead time there. In co-op the other seats do
// see it, so the full count applies. This is what makes a lesson's bot act promptly
// instead of pausing 1.56 s for a panel the player never gets.
func revealBudget(events []engine.Event, solo bool) time.Duration {
	var total time.Duration
	paymentSeat := -1 // no payment run open: seats are >= 0
	paymentFaces := 0
	// A flying panel costs one stagger interval per extra face: the client flips them one
	// at a time, so the panel really is that much longer. A payment arrives as one event
	// per card, so its faces are counted across the run and charged when the run closes.
	stagger := func(faces int) {
		if faces > 1 {
			total += time.Duration(faces-1) * revealStagger
		}
	}
	closePayment := func() {
		if paymentSeat >= 0 {
			stagger(paymentFaces)
			paymentSeat = -1
			paymentFaces = 0
		}
	}
	for _, ev := range events {
		switch ev.Type {
		case engine.EvSuffer:
			if ev.Seat != paymentSeat {
				closePayment()
				if !solo {
					total += revealPanel
				}
				paymentSeat = ev.Seat
			}
			if !solo {
				paymentFaces += len(ev.Cards)
			}
		case engine.EvPlay:
			closePayment()
			if len(ev.Cards) > 0 && !solo {
				total += revealPanel
				stagger(len(ev.Cards))
			}
		case engine.EvDefeat, engine.EvEnemyReveal:
			closePayment()
			if len(ev.Cards) > 0 {
				total += royalPanel
				// The killing blow that lands exactly is the beat the lesson is about:
				// the client holds that panel 300 ms longer, so the server must too.
				if ev.Type == engine.EvDefeat && isExactNote(ev.Note) {
					total += exactHold
				}
			}
		default:
			closePayment()
		}
	}
	closePayment()
	if total > maxRevealBudget {
		return maxRevealBudget
	}
	return total
}

// revealWaitLocked is the remaining blocked time for the table reveal, or zero when
// nothing is on screen. Caller holds sess.mu. It is the one gate every bot driver must
// ask, so the reveal cannot be bypassed by a second caller later.
func (s *Store) revealWaitLocked(sess *Session) time.Duration {
	if sess.revealUntil.IsZero() {
		return 0
	}
	if wait := sess.revealUntil.Sub(s.now()); wait > 0 {
		return wait
	}
	return 0
}

// extendReveal is the reveal gate's only arithmetic. It answers "how long may the bots
// wait, given a deadline that may still be running". A shorter action cannot cancel an
// earlier, longer reveal: humans are not gated, so the seat that just queued four panels
// can immediately take a zero-panel action, and clearing the deadline there let a bot act
// on top of panels the table had not finished (A3 review, P1).
func extendReveal(until, now time.Time, budget time.Duration) time.Time {
	if budget <= 0 {
		return until
	}
	if next := now.Add(budget); next.After(until) {
		return next
	}
	return until
}
