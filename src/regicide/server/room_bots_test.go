package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"regicide/engine"
)

// botStepRoom gives a started three-seat room a bot in seats 1 and 2, with seat 1 holding
// the move and a frozen clock so a step can be taken without sleeping. Three seats because
// the turn has to be able to move from one bot to another; the step is taken directly, so
// no loop is armed.
func botStepRoom(t *testing.T) (host *roomClient, sess *Session, stop chan struct{}, base time.Time) {
	t.Helper()
	host = newRoomClient(t)
	host.createRoom("simple")
	for i := 0; i < 2; i++ {
		guest := *host
		guest.join()
	}
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess = mustSession(t, host)
	base = time.Now()
	host.store.now = func() time.Time { return base }
	sess.mu.Lock()
	sess.Room.Seats[1].Bot = true
	sess.Room.Seats[2].Bot = true
	sess.Game.ActiveSeat = 1
	sess.Game.SeatChoice = nil
	// A step belongs to an armed loop: without the arm a step must not apply at all (A7),
	// so the test arms the identity the loop would have, without launching a goroutine.
	sess.botStop = make(chan struct{})
	sess.botRunning = true
	sess.botArmEpoch = sess.botEpoch
	stop = sess.botStop
	sess.mu.Unlock()
	return host, sess, stop, base
}

// sessionStateHash is everything a step could write: the sequence and the whole game, not
// just the projection one viewer would see.
func sessionStateHash(t *testing.T, sess *Session) string {
	t.Helper()
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sessionStateHashLocked(t, sess)
}

// sessionStateHashLocked is sessionStateHash for a caller that already holds sess.mu.
func sessionStateHashLocked(t *testing.T, sess *Session) string {
	t.Helper()
	raw, err := json.Marshal(struct {
		Seq  int         `json:"seq"`
		Game engine.Game `json:"game"`
	}{Seq: sess.Seq, Game: sess.Game})
	if err != nil {
		t.Fatalf("hash the session: %v", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// TestBotRefusalWait is a contract pin, not independent behaviour: it restates the seven
// canned errors the classifier must answer, and several rows would still pass if botStep
// never called the classifier. The moved-turn and permanent-refusal step tests are the ones
// that prove the classification in the loop. A moved position is retried on the tick floor;
// every refusal the same position would repeat keeps the pace, because a floor retry of one
// of those is a busy loop -- and an illegal policy step would be refused forever.
func TestBotRefusalWait(t *testing.T) {
	host, _ := startedRoom(t)
	store := host.store
	pace := store.botInterval()
	if pace <= botTickFloor {
		t.Fatalf("the pace %v is not above the floor %v: the two answers cannot be told apart", pace, botTickFloor)
	}
	cases := []struct {
		name   string
		err    error
		wait   time.Duration
		report bool
	}{
		{"a sequence that moved", ErrStaleSeq, botTickFloor, false},
		{"an arm that moved", fmt.Errorf("apply for bot: %w", ErrStaleSeq), botTickFloor, false},
		{"a turn that moved to another seat", ErrNotYourTurn, botTickFloor, false},
		{"a policy step the rules reject", fmt.Errorf("apply for bot: %w", engine.ErrIllegal), pace, true},
		{"a cancelled table", ErrCancelled, pace, true},
		{"a table back in a waiting room", ErrRoomStarted, pace, true},
		{"a body that cannot be built", errors.New("encode: bad event"), pace, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wait, report := store.botRefusalWait(tc.err)
			if wait != tc.wait {
				t.Fatalf("wait = %v, want %v", wait, tc.wait)
			}
			if report != tc.report {
				t.Fatalf("report = %v, want %v", report, tc.report)
			}
		})
	}
}

// A step whose turn moves under it is refused as not the actor's, and that refusal answers
// on the floor: the position the decision was made against is gone, so the loop looks again
// rather than leaving the bot frozen for a whole pace. The refused step writes nothing.
func TestBotStepOnAMovedTurnRetriesOnTheFloor(t *testing.T) {
	host, sess, stop, _ := botStepRoom(t)
	store := host.store
	var afterRefusal string
	store.botStepHook = func(s *Session) {
		s.mu.Lock()
		s.Game.ActiveSeat = 2 // the turn moved to the other bot while seat 1 was deciding
		afterRefusal = sessionStateHashLocked(t, s)
		s.mu.Unlock()
	}
	defer func() { store.botStepHook = nil }()

	if wait := store.botStep(sess, stop); wait != botTickFloor {
		t.Fatalf("a step refused as not the actor's waited %v, want the tick floor %v", wait, botTickFloor)
	}
	if got := store.botRefused.Load(); got != 1 {
		t.Fatalf("refused steps = %d, want 1", got)
	}
	if got := sessionStateHash(t, sess); got != afterRefusal {
		t.Fatal("the refused step changed the session")
	}
}

// The stale-seq path as the table produces it: a player's heartbeat reclaims the bot-held
// seat between the decision and the write. It is refused as stale and still answers on the
// floor, and the refused step itself writes nothing over the reclaim.
func TestBotStepOnAReclaimStillReturnsTheFloor(t *testing.T) {
	host, sess, stop, _ := botStepRoom(t)
	store := host.store
	var afterReclaim string
	store.botStepHook = func(s *Session) {
		store.TouchSeat(s, 1) // the owner is back: the seat is a human's again and Seq moved
		afterReclaim = sessionStateHash(t, s)
	}
	defer func() { store.botStepHook = nil }()

	if wait := store.botStep(sess, stop); wait != botTickFloor {
		t.Fatalf("a step refused as stale waited %v, want the tick floor %v", wait, botTickFloor)
	}
	if got := store.botRefused.Load(); got != 1 {
		t.Fatalf("refused steps = %d, want 1", got)
	}
	if got := sessionStateHash(t, sess); got != afterReclaim {
		t.Fatal("the refused step changed the session after the reclaim")
	}
}

// The other half of the table, through the loop: a refusal the same position repeats keeps
// the pace. A seat choice with no seat on offer is the shape a policy/engine disagreement
// takes -- the view offers no choice, so the policy names a play, and the rules refuse every
// action but the choice -- and the second look is refused the same way. On the floor this
// would spin; on the pace it waits, and the tally is what makes it visible.
func TestBotStepOnAPermanentRefusalWaitsThePace(t *testing.T) {
	host, sess, stop, _ := botStepRoom(t)
	store := host.store
	pace := store.botInterval()
	var logged []string
	store.logf = func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	}
	sess.mu.Lock()
	sess.Game.SeatChoice = &engine.SeatChoice{By: 1}
	sess.Game.ActiveSeat = 2
	before := sessionStateHashLocked(t, sess)
	sess.mu.Unlock()

	for look := 1; look <= 2; look++ {
		if wait := store.botStep(sess, stop); wait != pace {
			t.Fatalf("look %d on a permanent refusal waited %v, want one pace %v", look, wait, pace)
		}
		if got := store.botRefused.Load(); got != int64(look) {
			t.Fatalf("refused steps after look %d = %d, want %d", look, got, look)
		}
	}
	if got := sessionStateHash(t, sess); got != before {
		t.Fatal("the refused steps changed the session")
	}
	if len(logged) != 2 {
		t.Fatalf("paced refusals logged %d line(s), want 2: %v", len(logged), logged)
	}
	if !strings.Contains(logged[1], "refused (2 since start)") {
		t.Fatalf("the log line does not carry the refused tally: %q", logged[1])
	}
	// Name the row this test sets up: a refusal for another reason could keep the pace,
	// the tally and the count without proving the ErrIllegal classification.
	if !strings.Contains(logged[1], engine.ErrIllegal.Error()) {
		t.Fatalf("the paced refusal was not the illegal action: %q", logged[1])
	}
}

// The reveal gate still wins, and it is not a fast retry: while a reveal is on the table the
// step returns exactly the time left and never reaches the decision or a refusal, so nothing
// can spin behind the gate.
func TestBotStepRevealGateBeatsTheFastRetry(t *testing.T) {
	host, sess, stop, base := botStepRoom(t)
	store := host.store
	before := sessionStateHash(t, sess)
	sess.mu.Lock()
	sess.revealUntil = base.Add(700 * time.Millisecond)
	sess.mu.Unlock()
	store.botStepHook = func(s *Session) {
		t.Error("the bot decided while a reveal was on the table")
	}
	defer func() { store.botStepHook = nil }()

	if wait := store.botStep(sess, stop); wait != 700*time.Millisecond {
		t.Fatalf("a step behind a reveal waited %v, want the 700ms left", wait)
	}
	if got := store.botRefused.Load(); got != 0 {
		t.Fatalf("a reveal wait was counted as a refusal: %d", got)
	}
	if got := sessionStateHash(t, sess); got != before {
		t.Fatal("the bot acted while a reveal was on the table")
	}
}
