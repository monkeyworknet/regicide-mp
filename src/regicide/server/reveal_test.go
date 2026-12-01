package server

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"regicide/engine"
)

// TestRevealBudget pins the server's mirror of the browser reveal. The numbers are the
// client's own (format.js REVEAL_TIMING), and TestRevealBudgetFixture proves the two
// sides count the same panels; if either side changes, one of the two goes red.
func TestRevealBudget(t *testing.T) {
	play := engine.Event{Type: engine.EvPlay, Cards: []engine.CardID{"10S"}}
	suffer := func(seat int) engine.Event {
		return engine.Event{Type: engine.EvSuffer, Seat: seat, Cards: []engine.CardID{"2D"}}
	}
	royal := func(kind string) engine.Event {
		return engine.Event{Type: kind, Cards: []engine.CardID{"JS"}}
	}
	cases := []struct {
		name   string
		events []engine.Event
		want   time.Duration
	}{
		{"nothing", nil, 0},
		// D-98: a play panel is 1100 + 420 + 40 = 1.56 s.
		{"a play holds and flies", []engine.Event{play}, 1560 * time.Millisecond},
		{"a Jester play is one panel", []engine.Event{{Type: engine.EvPlay, Cards: []engine.CardID{"J1"}}}, 1560 * time.Millisecond},
		{"a play with no cards shows nothing", []engine.Event{{Type: engine.EvPlay}}, 0},
		// A panel that flies its cards staggers one face per 80 ms, so three faces add 160.
		{"a three-card play staggers its faces", []engine.Event{{Type: engine.EvPlay, Cards: []engine.CardID{"2C", "2S", "5D"}}}, 1720 * time.Millisecond},
		// A payment arrives as one event per card: the run is one panel, counted across it.
		{"a payment of three cards is one panel", []engine.Event{suffer(1), suffer(1), suffer(1)}, 1720 * time.Millisecond},
		{"two seats paying is two panels", []engine.Event{suffer(0), suffer(1)}, 3120 * time.Millisecond},
		{"a separated payment is a new panel", []engine.Event{suffer(1), {Type: engine.EvDamage}, suffer(1)}, 3120 * time.Millisecond},
		{"a defeat and the next royal enters", []engine.Event{royal(engine.EvDefeat), royal(engine.EvEnemyReveal)}, 2520 * time.Millisecond},
		{"a royal with no cards shows nothing", []engine.Event{{Type: engine.EvDefeat}}, 0},
		// The exact kill is the beat the lesson is about: +300 ms on that panel.
		{"an exact defeat is held longer", []engine.Event{{Type: engine.EvDefeat, Cards: []engine.CardID{"JS"}, Note: "exact"}}, 1560 * time.Millisecond},
		{"an ordinary defeat is not", []engine.Event{{Type: engine.EvDefeat, Cards: []engine.CardID{"JS"}, Note: "overkill"}}, 1260 * time.Millisecond},
		{"a long turn is not capped", []engine.Event{play, royal(engine.EvDefeat), royal(engine.EvEnemyReveal)}, 4080 * time.Millisecond},
		{"five panels are not capped", []engine.Event{play, play, play, play, play}, 7800 * time.Millisecond},
		{"a malformed log is capped", []engine.Event{play, play, play, play, play, play}, maxRevealBudget},
	}
	for _, tc := range cases {
		if got := revealBudget(tc.events, false); got != tc.want {
			t.Errorf("%s: revealBudget = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// botRoom gives a started room a bot in seat 1 holding the move, with a frozen clock so
// the gate can be stepped without sleeping.
func botRoom(t *testing.T) (*roomClient, *Session, *time.Time) {
	t.Helper()
	host, _ := startedRoom(t)
	sess := mustSession(t, host)
	base := time.Now()
	host.store.now = func() time.Time { return base }
	sess.mu.Lock()
	sess.Room.Seats[1].Bot = true
	sess.Game.ActiveSeat = 1
	sess.Game.SeatChoice = nil
	// A step belongs to an armed loop: without the arm a step must not apply at all (A7), so the test
	// arms the identity the loop would have, without launching a goroutine.
	sess.botStop = make(chan struct{})
	sess.botRunning = true
	sess.botArmEpoch = sess.botEpoch
	sess.mu.Unlock()
	return host, sess, &base
}

// TestBotWaitsForReveal is the operator's request as a test: while a reveal is on the
// table, the bot does not act; once it clears, the next action follows.
func TestBotWaitsForReveal(t *testing.T) {
	host, sess, base := botRoom(t)

	sess.mu.Lock()
	sess.revealUntil = base.Add(900 * time.Millisecond)
	seq := sess.Seq
	// The loop's own identity: a step is only applied while the arm that minted it is still current.
	stop := sess.botStop
	sess.mu.Unlock()

	if wait := host.store.botStep(sess, stop); wait < 800*time.Millisecond || wait > 900*time.Millisecond {
		t.Fatalf("botStep wait = %v, want the 900ms of reveal left", wait)
	}
	sess.mu.Lock()
	if sess.Seq != seq {
		t.Fatalf("bot acted while a reveal was on the table: seq %d -> %d", seq, sess.Seq)
	}
	sess.mu.Unlock()

	// The clock passes the reveal: the next look acts once, then waits a beat.
	later := base.Add(time.Second)
	host.store.now = func() time.Time { return later }
	if wait := host.store.botStep(sess, stop); wait != host.store.botInterval() {
		t.Fatalf("botStep wait after the reveal = %v, want one pace", wait)
	}
	sess.mu.Lock()
	if sess.Seq == seq {
		t.Fatalf("bot did not act after the reveal cleared")
	}
	sess.mu.Unlock()
}

// TestHumanActionStampsReveal: a human play is news to the other seats, so it stamps
// the same gate a bot's play does. The budget must equal the reveal of the events the
// action produced, not a constant.
func TestHumanActionStampsReveal(t *testing.T) {
	host, _ := startedRoom(t)
	sess := mustSession(t, host)
	base := time.Now()
	host.store.now = func() time.Time { return base }

	sess.mu.Lock()
	sess.Game.ActiveSeat = 0
	sess.Game.SeatChoice = nil
	var play engine.Play
	for _, act := range engine.LegalActions(&sess.Game) {
		if p, ok := act.(engine.Play); ok {
			play = p
			break
		}
	}
	sess.mu.Unlock()
	if len(play.CardIDs) == 0 {
		t.Fatalf("the deal offered no play action")
	}

	_, events, _, err := host.store.ApplyFor(sess, 0, "", -1, play)
	if err != nil {
		t.Fatalf("ApplyFor: %v", err)
	}
	want := revealBudget(events, false)
	if want == 0 {
		t.Fatalf("a play event batch had no reveal budget: %v", events)
	}
	sess.mu.Lock()
	got := sess.revealUntil.Sub(base)
	sess.mu.Unlock()
	if got != want {
		t.Fatalf("revealUntil = %v, want %v", got, want)
	}
}

// TestPlayAgainClearsRevealGate: a new deal must not inherit the finished game's gate.
func TestPlayAgainClearsRevealGate(t *testing.T) {
	host, _ := startedRoom(t)
	sess := mustSession(t, host)
	sess.mu.Lock()
	sess.revealUntil = time.Now().Add(time.Minute)
	sess.Game.Phase = engine.Won
	sess.mu.Unlock()

	if err := host.store.PlayAgain(sess, 0, -1); err != nil {
		t.Fatalf("PlayAgain: %v", err)
	}
	sess.mu.Lock()
	gate := sess.revealUntil
	sess.mu.Unlock()
	if !gate.IsZero() {
		t.Fatalf("re-deal kept the old gate: %v", gate)
	}
}

// TestGCKeepsASessionThatActedDuringTheDrain pins the race the 0.9.8 whole-tree review
// found: GC releases the store lock to drain a stale session's writes, and an action
// can land in that window. Deleting the table then loses a live game (the next poll
// 404s and the queued persist recreates a headerless file).
func TestGCKeepsASessionThatActedDuringTheDrain(t *testing.T) {
	host, _ := startedRoom(t)
	sess := mustSession(t, host)
	code := sess.Room.Code
	// The table is stale by the clock GC will use.
	base := time.Now()
	host.store.now = func() time.Time { return base.Add(3 * time.Hour) }
	// In the window between GC's idle check and its drain, a player acts. The hook is
	// the same kind of test seam as writeHook: it makes an otherwise timing-dependent
	// window deterministic.
	host.store.gcHook = func(s *Session) {
		s.mu.Lock()
		seat := s.Game.ActiveSeat
		var play engine.Play
		for _, act := range engine.LegalActions(&s.Game) {
			if p, ok := act.(engine.Play); ok {
				play = p
				break
			}
		}
		s.mu.Unlock()
		if len(play.CardIDs) == 0 {
			t.Errorf("no play in the hook")
			return
		}
		if _, _, _, err := host.store.ApplyFor(s, seat, "", -1, play); err != nil {
			t.Errorf("action during the drain: %v", err)
		}
	}

	if n := host.store.GC(time.Hour); n != 0 {
		t.Fatalf("GC deleted %d live session(s)", n)
	}
	if _, ok := host.store.ByCode(code); !ok {
		t.Fatalf("the table that acted during the drain is gone")
	}
	sess.mu.Lock()
	gate := sess.revealUntil
	sess.mu.Unlock()
	if gate.IsZero() {
		t.Fatalf("the action in the hook did not reach the session")
	}
}

// TestRevealBudgetFixture is the parity proof, not a copy of the numbers: the same event
// batches are read by this test and by the node test in src/test/js/ui.test.mjs, and both
// must arrive at the same milliseconds. Equal constants alone would still allow the two
// sides to count different panels (A3.5).
func TestRevealBudgetFixture(t *testing.T) {
	raw, err := os.ReadFile("../../test/data/reveal-budget.json")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	var doc struct {
		Cases []struct {
			Name   string         `json:"name"`
			Events []engine.Event `json:"events"`
			Ms     int            `json:"ms"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	if len(doc.Cases) == 0 {
		t.Fatal("fixture has no cases")
	}
	for _, tc := range doc.Cases {
		want := time.Duration(tc.Ms) * time.Millisecond
		if got := revealBudget(tc.Events, false); got != want {
			t.Errorf("%s: revealBudget = %v, want %v", tc.Name, got, want)
		}
	}
}

// A3 review P1: a zero-panel action must not clear a reveal that is still playing. The
// seat that queued four panels can act again immediately (humans are not gated), and a
// yield or an end-payment carries no panel of its own.
func TestRevealGateExtendsInsteadOfResetting(t *testing.T) {
	base := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	running := base.Add(4 * time.Second)

	if got := extendReveal(running, base, 0); !got.Equal(running) {
		t.Errorf("a zero-panel action cleared the gate: %v, want %v", got, running)
	}
	if got := extendReveal(running, base, time.Second); !got.Equal(running) {
		t.Errorf("a shorter action shortened the gate: %v, want %v", got, running)
	}
	if got := extendReveal(base, base, 2*time.Second); !got.Equal(base.Add(2 * time.Second)) {
		t.Errorf("a panel did not arm the gate: %v", got)
	}
	later := base.Add(6 * time.Second)
	if got := extendReveal(running, base, 6*time.Second); !got.Equal(later) {
		t.Errorf("a longer action did not extend the gate: %v, want %v", got, later)
	}
}

// A solo table shows royal news only: a played card already left its own hand and nobody
// else is watching, so budgeting a play or payment panel there is dead time the bot pays.
func TestRevealBudgetSoloCountsRoyalNewsOnly(t *testing.T) {
	play := engine.Event{Type: engine.EvPlay, Seat: 0, Cards: []engine.CardID{"9S"}}
	suffer := engine.Event{Type: engine.EvSuffer, Seat: 0, Cards: []engine.CardID{"8C"}}
	defeat := engine.Event{Type: engine.EvDefeat, Cards: []engine.CardID{"JS"}, Note: "exact"}
	enter := engine.Event{Type: engine.EvEnemyReveal, Cards: []engine.CardID{"JH"}}

	if got := revealBudget([]engine.Event{play}, true); got != 0 {
		t.Errorf("solo play budget = %v, want 0 (no panel is shown)", got)
	}
	if got := revealBudget([]engine.Event{suffer, suffer}, true); got != 0 {
		t.Errorf("solo payment budget = %v, want 0", got)
	}
	if got := revealBudget([]engine.Event{play, defeat, enter}, true); got != 1560*time.Millisecond+1260*time.Millisecond {
		t.Errorf("solo kill budget = %v, want the exact defeat and the entry only", got)
	}
	// The same batch at a co-op table also pays for the play panel.
	if got := revealBudget([]engine.Event{play, defeat, enter}, false); got != 1560*time.Millisecond+1560*time.Millisecond+1260*time.Millisecond {
		t.Errorf("co-op kill budget = %v, want the play too", got)
	}
}

// TestZeroPanelActionKeepsTheRevealGate is the integration proof the recheck asked for:
// the property belongs to ApplyFor, not to extendReveal. A deadline that is still running
// must survive an action whose events carry no panel of their own, which is the case
// hy4 found (a human who just queued four panels can immediately end a payment or yield).
// On the pre-fix code the gate was cleared and this fails.
func TestZeroPanelActionKeepsTheRevealGate(t *testing.T) {
	host, _ := startedRoom(t)
	sess := mustSession(t, host)
	base := time.Now()
	host.store.now = func() time.Time { return base }

	sess.mu.Lock()
	sess.Game.ActiveSeat = 0
	sess.Game.SeatChoice = nil
	sess.revealUntil = base.Add(4 * time.Second) // a reveal still playing
	// Pick a legal action whose events carry no panel, by asking the engine on a copy.
	var zero engine.Action
	for _, act := range engine.LegalActions(&sess.Game) {
		_, evs, err := engine.Transition(sess.Game, act, engine.NewRandAt(sess.Game.Seed, sess.Game.RGNDraws))
		if err == nil && revealBudget(evs, false) == 0 {
			zero = act
			break
		}
	}
	running := sess.revealUntil
	sess.mu.Unlock()
	if zero == nil {
		t.Skip("this deal offers no panel-free action; the gate's arithmetic is pinned by TestRevealGateExtendsInsteadOfResetting")
	}

	if _, _, _, err := host.store.ApplyFor(sess, 0, "", -1, zero); err != nil {
		t.Fatalf("ApplyFor(%s): %v", engine.ActionName(zero), err)
	}
	sess.mu.Lock()
	got := sess.revealUntil
	sess.mu.Unlock()
	if !got.Equal(running) {
		t.Fatalf("a panel-free %s changed the reveal gate: %v, want %v", engine.ActionName(zero), got, running)
	}
}
