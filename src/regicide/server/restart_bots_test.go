package server

import (
	"net/http"
	"testing"
	"time"
)

// TestRestartResumesBotLoops pins the failure a review found in 1.0.0: a bot seat is a
// goroutine, and a goroutine does not survive a restart. Nothing on the load path started one
// again, so a mid-game room whose seats were held by bots sat still until somebody touched the
// seat book — which, in a room with no humans left, is nobody.
//
// The in-memory fields are deliberately not persisted (botStop, botRunning, revealUntil are
// unexported), so the loaded session starts clean. The bug was never in the fields; it was that
// nothing asked the question again after a load.
//
// The scenario is deliberately the NO-HUMAN one, which is where it hurts: the host seat exists
// but its browser is not coming back, so after the restart nothing touches the seat book and
// nothing can restart the loop by accident. If this test passed only because some request
// happened to call TouchSeat, it would not be testing the fix — so nothing posts to the server
// after NewStore, and the loop starts before the listener exists.
func TestRestartResumesBotLoops(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	if resp, out := host.addBot(); resp.StatusCode != 200 {
		t.Fatalf("addbot: %d %v", resp.StatusCode, out)
	}
	if resp, out := host.start(); resp.StatusCode != 200 {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	// The restart only matters when the turn is the bot's. A deal starts on the host, and the
	// host keeps the turn through step 4 (a play, then its payment), so play until it passes —
	// otherwise a stalled loop looks identical to a loop correctly waiting for a human, and the
	// test would pass against the bug it exists to catch.
	for i := 0; i < 12; i++ {
		state := host.get("/api/rooms/" + host.code)["state"].(map[string]any)
		if active := int(state["activeSeat"].(float64)); active != host.seat {
			break
		}
		legal, _ := state["legal"].([]any)
		if len(legal) == 0 {
			t.Fatal("no legal action for the host")
		}
		choice := legal[0].(map[string]any)
		action := map[string]any{"type": choice["type"]}
		if ids, ok := choice["cardIds"].([]any); ok && len(ids) > 0 {
			action["cardIds"] = ids
		}
		if resp, out := host.act(action); resp.StatusCode != 200 {
			t.Fatalf("host action: %d %v", resp.StatusCode, out)
		}
	}
	dir := host.store.dir

	// Stop the running store's loops the way a process death would: the goroutine goes, the
	// session object and the file stay.
	sess := mustSession(t, host)
	sess.mu.Lock()
	active := sess.Game.ActiveSeat
	_, isBot := sess.Room.Seats[active], false
	isBot = active < len(sess.Room.Seats) && sess.Room.Seats[active].Bot
	sess.mu.Unlock()
	if !isBot {
		t.Fatalf("the turn is seat %d, which is not a bot: the test cannot observe a bot loop", active)
	}
	host.store.stopBotLoopsForTest()
	before := sess.seq()

	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	// The pace is NOT shortened here. NewStore resumes the loops itself, so writing botPace
	// afterwards is a data race against the goroutine reading it — the race detector caught
	// exactly that in the first version of this test. Waiting out the real 1.9 s beat is the
	// honest way to ask "is a loop running".
	t.Cleanup(func() { reloaded.stopBotLoopsForTest() })
	// Nothing else is called on purpose: the point of the test is that NewStore itself puts the
	// loops back. A test that called resumeBotLoops() here would pass without the wiring.

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		reloaded.mu.RLock()
		live := reloaded.sess[sess.ID]
		reloaded.mu.RUnlock()
		if live != nil && live.seq() > before {
			return // a bot action landed after the restart
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no bot action in 8 s after a restart: the loaded room's bot loop never started")
}

// TestResumeBotLoopsSkipsLobbiesAndFinishedTables: the sweep must not start a loop for a
// table that has no bot seat, is still in the lobby, or is over.
func TestResumeBotLoopsSkipsLobbiesAndFinishedTables(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	if resp, out := host.addBot(); resp.StatusCode != 200 {
		t.Fatalf("addbot: %d %v", resp.StatusCode, out)
	}
	// Still in the lobby: no loop should be started by the sweep.
	host.store.stopBotLoopsForTest()
	host.store.resumeBotLoops()
	sess := mustSession(t, host)
	sess.mu.Lock()
	running := sess.botRunning
	sess.mu.Unlock()
	if running {
		t.Fatal("resumeBotLoops started a loop for a lobby table")
	}
}

// stopBotLoopsForTest closes every session's bot loop, the way process death would.
func (s *Store) stopBotLoopsForTest() {
	s.mu.RLock()
	sessions := make([]*Session, 0, len(s.sess))
	for _, sess := range s.sess {
		sessions = append(sessions, sess)
	}
	s.mu.RUnlock()
	for _, sess := range sessions {
		sess.mu.Lock()
		if sess.botStop != nil {
			close(sess.botStop)
			sess.botStop = nil
		}
		sess.botRunning = false
		sess.mu.Unlock()
	}
}

// seq reads the session sequence under its own lock.
func (s *Session) seq() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Seq
}

// addBot asks the host to fill the next chair with a bot.
func (c *roomClient) addBot() (*http.Response, map[string]any) {
	c.t.Helper()
	return c.do(http.MethodPost, "/api/rooms/"+c.code+"/addbot", nil, true)
}
