package server

// The D-99 write-path proofs (ADR-017, T2.2): no file I/O under sess.mu, one FIFO order,
// a confirmed write that waits after the unlock, and a deleted session whose files no
// queued write can recreate. Be honest about which proofs discriminate: Store.writeFile
// is a seam this stage introduced, so the E9 latency test cannot run on pre-fix code;
// the FIFO-order and storm assertions would pass pre-fix too. The confirmed-vs-queued
// controls are the parked join in TestConfirmedWriteWaitsForItsJob, the parked create in
// TestCreateWaitsForItsSnapshot, and TestStateReturningRoomWritesAreConfirmed — twelve
// table rows plus the room-action and solo-action subtests — which together cover the 17
// confirmed call sites.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"regicide/engine"
	"regicide/replay"
)

// lockedLogBuffer collects log.Printf output for a test. log.Logger serializes its
// writes; the buffer also guards the test's read after a background writer has run.
type lockedLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedLogBuffer) lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := strings.TrimSuffix(b.buf.String(), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// writeQueueLines ignores the server's unrelated startup lines (the web build note):
// the count under test is the write-path diagnostics only.
func (b *lockedLogBuffer) writeQueueLines() []string {
	var out []string
	for _, line := range b.lines() {
		if strings.HasPrefix(line, "write queue:") {
			out = append(out, line)
		}
	}
	return out
}

// parkWrites replaces a store's snapshot writer with one that holds the first call until
// release is closed. It reports the park on entered exactly once.
type parkWrites struct {
	store   *Store
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func parkNextWrite(store *Store) *parkWrites {
	p := &parkWrites{store: store, entered: make(chan struct{}, 1), release: make(chan struct{})}
	// writeFile is a field the session's writer goroutine reads for every job, so the park
	// must not be installed while jobs are in flight: every caller below installs it after
	// drainWrites/FlushWrites has joined the writer, or after a confirmed call whose wait
	// orders every job queued before it. Installing it on a busy store races the writer.
	store.writeFile = func(path string, data []byte) error {
		p.once.Do(func() {
			p.entered <- struct{}{}
			<-p.release
		})
		return writeFileAtomic(path, data)
	}
	return p
}

func (p *parkWrites) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-p.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no session write reached the disk")
	}
}

// actionFor turns one offered view into the action that plays it.
func actionFor(v engine.ActionView) (engine.Action, bool) {
	switch v.Type {
	case "play":
		if len(v.CardIDs) == 0 {
			return nil, false
		}
		return engine.Play{CardIDs: v.CardIDs}, true
	case "pay_damage":
		if len(v.CardIDs) == 0 {
			return nil, false
		}
		return engine.PayDamage{CardIDs: v.CardIDs}, true
	case "end_payment":
		return engine.EndPayment{}, true
	case "yield":
		return engine.Yield{}, true
	case "flip_jester":
		return engine.FlipJester{}, true
	case "choose_next_seat":
		if v.Seat == nil {
			return nil, false
		}
		return engine.ChooseNextSeat{Seat: *v.Seat}, true
	}
	return nil, false
}

// wireActionFromView turns one offered action into the JSON body the action routes take.
func wireActionFromView(v map[string]any) map[string]any {
	action := map[string]any{"type": v["type"]}
	if ids, ok := v["cardIds"].([]any); ok && len(ids) > 0 {
		action["cardIds"] = ids
	}
	if seat, ok := v["seat"]; ok {
		action["seat"] = seat
	}
	return action
}

type actionAnswer struct {
	resp *http.Response
	out  map[string]any
}

// assertNoAnswer is the action paths' negative control. It runs AFTER waitForActionSeq
// and BEFORE the writer is released: a budget started when the request launched can
// expire before the handler has even applied the move, which would prove nothing.
// A non-blocking receive over an already-applied action cannot false-pass that way.
func assertNoAnswer(t *testing.T, answered <-chan actionAnswer) {
	t.Helper()
	select {
	case got := <-answered:
		t.Fatalf("the action answered %d before its snapshot landed", got.resp.StatusCode)
	default:
	}
}

// waitForActionSeq blocks until an action has moved the session's sequence, which it does
// in the same lock hold that enqueues its confirmed snapshot: once the sequence has moved,
// the action is waiting on (or queued behind) the writer.
func waitForActionSeq(t *testing.T, store *Store, sess *Session, before int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for store.Sequence(sess) == before {
		if time.Now().After(deadline) {
			t.Fatal("the action never reached its confirmed snapshot")
		}
		time.Sleep(time.Millisecond)
	}
}

// nextAction returns the first action the table offers, or false when the game is over.
func nextAction(state engine.ClientState) (engine.Action, bool) {
	for _, v := range state.Legal {
		if act, ok := actionFor(v); ok {
			return act, true
		}
	}
	return nil, false
}

// TestE9PollDoesNotWaitForABlockedWrite times a poll while a session write is parked in
// the filesystem. It is a latency proof for the new queue, NOT a revert proof: the park
// uses Store.writeFile, a seam this stage added, so pre-fix code cannot run the test.
// The bug it guards (a write under sess.mu blocking every poll) is real, but the
// pre-fix comparison has to be argued from the code, not from this test.
func TestE9PollDoesNotWaitForABlockedWrite(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	park := parkNextWrite(host.store)

	// A join is a confirmed write: its handler answers with a seat token, so it waits for
	// the snapshot — which is the write this test parks.
	joined := make(chan map[string]any, 1)
	go func() {
		guest := *host
		joined <- guest.join()
	}()
	park.waitEntered(t)

	// The write is in flight. A poll must not wait for it.
	const budget = 50 * time.Millisecond
	took := make(chan time.Duration, 1)
	go func() {
		start := time.Now()
		host.get("/api/rooms/" + host.code)
		took <- time.Since(start)
	}()
	select {
	case d := <-took:
		close(park.release)
		if d > budget {
			t.Fatalf("a poll waited %v behind an in-flight write, want under %v", d, budget)
		}
		t.Logf("E9: poll answered in %v while a session write was parked", d)
	case <-time.After(budget):
		close(park.release)
		t.Fatalf("a poll was still blocked behind an in-flight write after %v", budget)
	}

	if out := <-joined; out["token"] == nil || out["token"] == "" {
		t.Fatalf("the join answered without a seat token: %v", out)
	}
}

// TestConfirmedWriteWaitsForItsJob pins the confirmed half: a handler that hands out a
// credential does not answer until its own snapshot is on disk. Only that parked-join
// half is a real confirmed-vs-queued control. The FIFO-order half that follows would pass
// on pre-fix code — one writer wrote under the lock in action order — so it pins the new
// queue's ordering, not the conversion.
func TestConfirmedWriteWaitsForItsJob(t *testing.T) {
	srv := newTestServer(t)
	sess, _, token, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "WRITE-ORDER")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if token == "" {
		t.Fatal("create room answered without a token")
	}

	var mu sync.Mutex
	var order []int
	srv.store.writeHook = func(_ *Session, job writeJob) {
		if job.kind != writeSessionFile {
			return
		}
		mu.Lock()
		order = append(order, job.seq)
		mu.Unlock()
	}
	park := parkNextWrite(srv.store)

	// The join's snapshot is parked; the handler must not have answered yet.
	joined := make(chan struct {
		seat  int
		token string
		err   error
	}, 1)
	go func() {
		seat, tok, err := srv.store.JoinRoom(sess)
		joined <- struct {
			seat  int
			token string
			err   error
		}{seat, tok, err}
	}()
	park.waitEntered(t)
	select {
	case got := <-joined:
		t.Fatalf("the join answered (seat %d, err %v) before its snapshot landed", got.seat, got.err)
	case <-time.After(20 * time.Millisecond):
	}
	close(park.release)
	got := <-joined
	if got.err != nil || got.token == "" || got.seat != 1 {
		t.Fatalf("join = seat %d token %q err %v, want seat 1 with a token", got.seat, got.token, got.err)
	}

	// The promise the wait makes: the file already holds the joined room.
	raw, err := os.ReadFile(srv.store.sessionPath(sess.ID))
	if err != nil {
		t.Fatalf("session file after a confirmed join: %v", err)
	}
	var onDisk Session
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatalf("session file: %v", err)
	}
	if len(onDisk.Room.Seats) != 2 {
		t.Fatalf("the file the join waited for has %d seats, want 2", len(onDisk.Room.Seats))
	}
	joinSeq := onDisk.Seq

	// A later queued write cannot overtake it.
	sess.mu.Lock()
	sess.Room.Seats[0].Ready = true
	sess.Seq++
	sess.UpdatedAt = time.Now()
	srv.store.enqueuePersistLocked(sess)
	laterSeq := sess.Seq
	sess.mu.Unlock()
	srv.store.FlushWrites()

	mu.Lock()
	gotOrder := append([]int(nil), order...)
	mu.Unlock()
	joinAt, laterAt := -1, -1
	for i, seq := range gotOrder {
		if seq < 0 {
			continue
		}
		if seq == joinSeq && joinAt < 0 {
			joinAt = i
		}
		if seq == laterSeq && laterAt < 0 {
			laterAt = i
		}
		if i > 0 && gotOrder[i] < gotOrder[i-1] {
			t.Fatalf("the writer reordered snapshots: %v", gotOrder)
		}
	}
	if joinAt < 0 || laterAt < 0 || joinAt > laterAt {
		t.Fatalf("snapshot order %v: confirmed seq %d at %d, later seq %d at %d", gotOrder, joinSeq, joinAt, laterSeq, laterAt)
	}
}

// TestDeleteDuringDirectWriteDoesNotResurrect is the delete-resurrection proof: a request
// that already holds the Session pointer acts after the delete removed the files. Before
// D-99 that write was a direct persistLocked and recreated both the session file and the
// replay; now the tombstone and the writer's deleted re-check drop it.
func TestDeleteDuringDirectWriteDoesNotResurrect(t *testing.T) {
	srv := newTestServer(t)
	sess, err := srv.store.Create("RESURRECT-SEED", "official", engine.DefaultRules())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, state := srv.store.View(sess)
	act, ok := nextAction(state)
	if !ok {
		t.Fatalf("no action offered: %v", state.Legal)
	}

	srv.store.Delete(sess.ID)
	if _, err := os.Stat(srv.store.sessionPath(sess.ID)); !os.IsNotExist(err) {
		t.Fatalf("the delete left a session file: %v", err)
	}

	// The in-flight request: it looked the session up before the delete and still holds it.
	// Its snapshot is confirmed now, so the suppressed write comes back as errSessionDeleted
	// instead of being dropped silently; either way nothing may be recreated.
	if _, _, _, err := srv.store.Apply(sess, "late-1", -1, act); err != nil && !errors.Is(err, errSessionDeleted) {
		t.Fatalf("apply on the retained pointer: %v", err)
	}
	// The delete removed the session from the store, so FlushWrites would never visit it:
	// drain the session itself, which is also how a second writer (if the write was not
	// suppressed) is made to finish before the assertions.
	srv.store.drainWrites(sess)

	if _, err := os.Stat(srv.store.sessionPath(sess.ID)); !os.IsNotExist(err) {
		t.Fatalf("a write after the delete recreated the session file (err %v)", err)
	}
	if raw, ok := srv.store.replayFile(sess.ID); ok {
		t.Fatalf("a write after the delete recreated the replay (%d bytes)", len(raw))
	}
	// A reload finds nothing: the id is not in memory and has no file to load.
	if _, ok := srv.store.Get(sess.ID); ok {
		t.Fatal("a deleted session was reloaded from the file a queued write recreated")
	}
}

// TestDeleteWhileAReplayWriteIsPendingLeavesNoReplay: a replay step queued before a delete
// must not leave a log behind, and a step queued after the tombstone must not create one.
func TestDeleteWhileAReplayWriteIsPendingLeavesNoReplay(t *testing.T) {
	srv := newTestServer(t)
	sess, err := srv.store.Create("REPLAY-DELETE-SEED", "official", engine.DefaultRules())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, state := srv.store.View(sess)
	first, ok := nextAction(state)
	if !ok {
		t.Fatalf("no action offered: %v", state.Legal)
	}
	if _, _, _, err := srv.store.Apply(sess, "replay-1", -1, first); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if _, ok := srv.store.replayFile(sess.ID); !ok {
		t.Fatal("no replay after an action")
	}
	// Drain the first action's queue before installing the seam: the park is a field the
	// writer reads, and the writer that wrote the first action must be gone first.
	srv.store.drainWrites(sess)

	// Park the writer on the action's snapshot; its replay step is still queued behind it.
	_, state = srv.store.View(sess)
	second, ok := nextAction(state)
	if !ok {
		t.Fatalf("no second action offered: %v", state.Legal)
	}
	park := parkNextWrite(srv.store)
	// The action's snapshot is confirmed, so the call waits for the parked writer: drive it
	// from a goroutine, park it, then delete while it is in flight.
	applied := make(chan error, 1)
	go func() {
		_, _, _, err := srv.store.Apply(sess, "replay-2", -1, second)
		applied <- err
	}()
	park.waitEntered(t)

	deleted := make(chan struct{})
	go func() {
		srv.store.Delete(sess.ID)
		close(deleted)
	}()
	close(park.release)
	select {
	case <-deleted:
	case <-time.After(5 * time.Second):
		t.Fatal("Delete did not finish after the pending replay write was released")
	}
	if err := <-applied; err != nil && !errors.Is(err, errSessionDeleted) {
		t.Fatalf("second apply: %v", err)
	}

	if raw, ok := srv.store.replayFile(sess.ID); ok {
		t.Fatalf("a deleted session kept a replay of %d bytes", len(raw))
	}
	if _, err := os.Stat(srv.store.sessionPath(sess.ID)); !os.IsNotExist(err) {
		t.Fatalf("a deleted session kept its file: %v", err)
	}
}

// TestTombstoneSuppressesSecondSessionLoadedAfterDelete pins the drain-timeout case: a
// stranded write puts the deleted file back, Get loads a SECOND Session for the same id,
// and that pointer must still be unable to write. This is the case the tombstone exists
// for — a retained pointer outliving Delete, which now returns when the drain times out.
func TestTombstoneSuppressesSecondSessionLoadedAfterDelete(t *testing.T) {
	srv := newTestServer(t)
	sess, err := srv.store.Create("SECOND-LOAD", "official", engine.DefaultRules())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	srv.store.FlushWrites()
	raw, err := os.ReadFile(srv.store.sessionPath(sess.ID))
	if err != nil {
		t.Fatalf("session file before delete: %v", err)
	}
	hooked := make(chan struct{}, 1)
	srv.store.writeHook = func(_ *Session, _ writeJob) {
		select {
		case hooked <- struct{}{}:
		default:
		}
	}
	srv.store.Delete(sess.ID)

	// A job abandoned by a timed-out drain lands after the delete. Get then loads a
	// fresh Session from that file; it is a different pointer with the deleted id.
	if err := os.WriteFile(srv.store.sessionPath(sess.ID), raw, 0o600); err != nil {
		t.Fatalf("restore the stranded file: %v", err)
	}
	loaded, ok := srv.store.Get(sess.ID)
	if !ok {
		t.Fatal("the stranded session file was not loaded")
	}
	if loaded == sess {
		t.Fatal("Get returned the deleted pointer instead of a second Session")
	}
	loaded.mu.Lock()
	loaded.UpdatedAt = loaded.UpdatedAt.Add(time.Hour)
	srv.store.enqueuePersistLocked(loaded)
	srv.store.startReplayLocked(loaded, false)
	loaded.mu.Unlock()
	srv.store.drainWrites(loaded)

	after, err := os.ReadFile(srv.store.sessionPath(sess.ID))
	if err != nil {
		t.Fatalf("session file after the second Session wrote: %v", err)
	}
	if !bytes.Equal(raw, after) {
		t.Fatal("a tombstoned Session overwrote the deleted file")
	}
	if replayRaw, ok := srv.store.replayFile(loaded.ID); ok {
		t.Fatalf("a tombstoned Session recreated a replay of %d bytes", len(replayRaw))
	}
	select {
	case <-hooked:
		t.Fatal("a write for a tombstoned id reached the writer")
	default:
	}
}

// TestDeleteDoesNotWaitForeverOnAStuckWriter: the delete bound. A wedged writer must not
// hold the delete: when the drain times out, Delete returns and leaves the files to the
// next sweep instead of removing them under the writer.
func TestDeleteDoesNotWaitForeverOnAStuckWriter(t *testing.T) {
	srv := newTestServer(t)
	srv.store.drainTimeout = 50 * time.Millisecond
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "STUCK-WRITER")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	park := parkNextWrite(srv.store)
	// A queued seat-book write parks the writer; the delete then has to give up on it.
	go func() { _ = srv.store.SetReady(sess, 0, true) }()
	park.waitEntered(t)

	start := time.Now()
	done := make(chan struct{})
	go func() {
		srv.store.Delete(sess.ID)
		close(done)
	}()
	select {
	case <-done:
		if took := time.Since(start); took > 2*time.Second {
			t.Fatalf("Delete held a stuck writer for %v", took)
		}
	case <-time.After(2 * time.Second):
		close(park.release)
		t.Fatal("Delete waited on a stuck writer instead of giving up at drainTimeout")
	}
	close(park.release)
	srv.store.drainTimeout = time.Second
}

// TestStateReturningRoomWritesAreConfirmed is the revert proof for every confirmed site
// on a session that already exists: rules, theme, the bot chair, readiness, cancel,
// play-again, the deal, a restart, taking a seat, a reconnect key, reclaiming one, joining
// a dealt table, and both action paths.
// Each answer hands the caller a board or a credential it acts on, so with a parked write
// ahead of it the call may not answer until the disk has caught up. Switching any one of
// them back to enqueuePersistLocked makes its subtest fail at the first select with an
// immediate answer. The two create sites and the join are proved by
// TestCreateWaitsForItsSnapshot and TestConfirmedWriteWaitsForItsJob: their subject is a
// session the table below does not have yet, or one it must be given. The two action paths
// are subtests below the table rather than rows: their witness is the HTTP response body,
// which the table's call signature does not carry.
func TestStateReturningRoomWritesAreConfirmed(t *testing.T) {
	// The reclaim case needs the key its prepare minted; a case runs once, so one variable
	// shared by that case's two closures is enough.
	var reclaimKey string
	cases := []struct {
		name    string
		prepare func(*testing.T, *Store, *Session)
		call    func(*Store, *Session) error
		check   func(*testing.T, *Session)
	}{
		{"rules", nil, func(store *Store, sess *Session) error {
			return store.SetRoomRules(sess, 0, engine.DefaultRules())
		}, nil},
		{"theme", nil, func(store *Store, sess *Session) error {
			return store.SetRoomThemeWith(sess, 0, "simple", JokerPick{})
		}, nil},
		{"bot seat", nil, func(store *Store, sess *Session) error {
			_, err := store.AddBotSeat(sess, 0)
			return err
		}, nil},
		{"ready", nil, func(store *Store, sess *Session) error {
			return store.SetReady(sess, 0, true)
		}, nil},
		{"cancel", nil, func(store *Store, sess *Session) error {
			return store.Cancel(sess, 0)
		}, func(t *testing.T, onDisk *Session) {
			t.Helper()
			if !onDisk.Room.Cancelled {
				t.Fatal("the answered cancel was not on disk")
			}
		}},
		{"play again", func(_ *testing.T, _ *Store, sess *Session) {
			sess.mu.Lock()
			sess.Game.Phase = engine.Won
			sess.Room.Lobby = false
			sess.mu.Unlock()
		}, func(store *Store, sess *Session) error {
			return store.PlayAgain(sess, 0, -1)
		}, func(t *testing.T, onDisk *Session) {
			t.Helper()
			if !onDisk.Room.Rematch {
				t.Fatal("the answered rematch lobby was not on disk")
			}
		}},
		{"start", func(t *testing.T, store *Store, sess *Session) {
			// A deal needs two ready seats; a join is ready by default, and it is
			// confirmed itself, so Prepare runs it before the writer is parked.
			if _, _, err := store.JoinRoom(sess); err != nil {
				t.Fatalf("prepare the second seat: %v", err)
			}
		}, func(store *Store, sess *Session) error {
			return store.Start(sess, 0, -1)
		}, func(t *testing.T, onDisk *Session) {
			t.Helper()
			if onDisk.Room.Lobby {
				t.Fatal("the dealt board was not on disk")
			}
		}},
		{"restart", func(t *testing.T, _ *Store, sess *Session) {
			sess.mu.Lock()
			sess.Game.Phase = engine.Won
			sess.Room.Lobby = false
			sess.mu.Unlock()
		}, func(store *Store, sess *Session) error {
			return store.RestartWith(sess, "RESTART-CONFIRM", "simple", engine.DefaultRules(), JokerPick{})
		}, func(t *testing.T, onDisk *Session) {
			t.Helper()
			if onDisk.Game.Phase == engine.Won {
				t.Fatal("the answered restart served the finished game on disk")
			}
		}},
		{"take seat", func(t *testing.T, store *Store, sess *Session) {
			if _, _, err := store.JoinRoom(sess); err != nil {
				t.Fatalf("prepare the second seat: %v", err)
			}
			// A seat that left is free at once: no five-minute reconnect window to wait
			// out, and no bot loop to race the assertions below.
			sess.mu.Lock()
			sess.Room.Seats[1].Left = true
			sess.mu.Unlock()
		}, func(store *Store, sess *Session) error {
			_, err := store.TakeSeat(sess, 0, 1)
			return err
		}, func(t *testing.T, onDisk *Session) {
			t.Helper()
			if onDisk.Room.Seats[1].Left {
				t.Fatal("the answered takeover left the seat marked left on disk")
			}
		}},
		{"seat invite", func(t *testing.T, store *Store, sess *Session) {
			if _, _, err := store.JoinRoom(sess); err != nil {
				t.Fatalf("prepare the second seat: %v", err)
			}
		}, func(store *Store, sess *Session) error {
			_, _, err := store.SeatInvite(sess, 0, 1)
			return err
		}, func(t *testing.T, onDisk *Session) {
			t.Helper()
			if onDisk.Room.Seats[1].RejoinKeyHash == "" {
				t.Fatal("the answered reconnect key was not on disk")
			}
		}},
		{"reclaim seat", func(t *testing.T, store *Store, sess *Session) {
			if _, _, err := store.JoinRoom(sess); err != nil {
				t.Fatalf("prepare the second seat: %v", err)
			}
			key, _, err := store.SeatInvite(sess, 0, 1)
			if err != nil {
				t.Fatalf("prepare the reconnect key: %v", err)
			}
			reclaimKey = key
		}, func(store *Store, sess *Session) error {
			_, err := store.ReclaimSeat(sess, 1, reclaimKey)
			return err
		}, func(t *testing.T, onDisk *Session) {
			t.Helper()
			if onDisk.Room.Seats[1].RejoinKeyHash != "" {
				t.Fatal("the answered reclaim left the used key on disk")
			}
		}},
		{"join dealt seat", func(t *testing.T, store *Store, sess *Session) {
			if _, _, err := store.JoinRoom(sess); err != nil {
				t.Fatalf("prepare the second seat: %v", err)
			}
			if err := store.Start(sess, 0, -1); err != nil {
				t.Fatalf("deal the table: %v", err)
			}
			if !store.drainWrites(sess) {
				t.Fatal("the deal writes did not drain")
			}
			sess.mu.Lock()
			sess.Room.Seats[1].Left = true
			sess.Room.Seats[1].TokenHash = ""
			sess.mu.Unlock()
		}, func(store *Store, sess *Session) error {
			_, _, err := store.JoinRoom(sess)
			return err
		}, func(t *testing.T, onDisk *Session) {
			t.Helper()
			if onDisk.Room.Seats[1].Left || onDisk.Room.Seats[1].TokenHash == "" {
				t.Fatal("the answered dealt-table join did not replace seat 1 on disk")
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServer(t)
			sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "CONFIRM-"+tc.name)
			if err != nil {
				t.Fatalf("create room: %v", err)
			}
			if !srv.store.drainWrites(sess) {
				t.Fatal("the create write did not drain")
			}
			if tc.prepare != nil {
				tc.prepare(t, srv.store, sess)
			}
			park := parkNextWrite(srv.store)
			// A queued job parks the writer; the confirmed job goes behind it.
			sess.mu.Lock()
			srv.store.enqueuePersistLocked(sess)
			sess.mu.Unlock()
			park.waitEntered(t)
			var once sync.Once
			release := func() { once.Do(func() { close(park.release) }) }

			answered := make(chan error, 1)
			go func() { answered <- tc.call(srv.store, sess) }()
			select {
			case err := <-answered:
				release()
				t.Fatalf("%s answered (err %v) before its snapshot landed", tc.name, err)
			case <-time.After(20 * time.Millisecond):
			}
			release()
			select {
			case err := <-answered:
				if err != nil {
					t.Fatalf("%s: %v", tc.name, err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%s did not answer after its snapshot landed", tc.name)
			}

			// No FlushWrites here: the confirmed answer is the promise. T1.3's rematch
			// restart proof must not need a drain to make this state durable.
			raw, err := os.ReadFile(srv.store.sessionPath(sess.ID))
			if err != nil {
				t.Fatalf("%s session file: %v", tc.name, err)
			}
			var onDisk Session
			if err := json.Unmarshal(raw, &onDisk); err != nil {
				t.Fatalf("%s session file: %v", tc.name, err)
			}
			if want := srv.store.Sequence(sess); onDisk.Seq != want {
				t.Fatalf("%s: disk seq %d, memory seq %d — the confirmed answer was a lie", tc.name, onDisk.Seq, want)
			}
			if tc.check != nil {
				tc.check(t, &onDisk)
			}
		})
	}

	// The room action answers with the board the acting seat acts on next, so its
	// snapshot is confirmed. The handler must not answer while that write is parked, and a
	// poll must still be served while it waits: the lock is released across the wait.
	t.Run("room action", func(t *testing.T) {
		host := newRoomClient(t)
		host.createRoom("simple")
		guest := *host
		guest.join()
		if resp, out := host.start(); resp.StatusCode != http.StatusOK {
			t.Fatalf("deal the table: %d %v", resp.StatusCode, out)
		}
		sess := mustSession(t, host)
		if !host.store.drainWrites(sess) {
			t.Fatal("the deal writes did not drain")
		}
		park := parkNextWrite(host.store)
		var once sync.Once
		release := func() { once.Do(func() { close(park.release) }) }
		defer release()
		sess.mu.Lock()
		host.store.enqueuePersistLocked(sess)
		sess.mu.Unlock()
		park.waitEntered(t)

		actor := host
		room := host.get("/api/rooms/" + host.code)
		legal, _ := room["state"].(map[string]any)["legal"].([]any)
		if len(legal) == 0 {
			actor = &guest
			room = guest.get("/api/rooms/" + guest.code)
			legal, _ = room["state"].(map[string]any)["legal"].([]any)
		}
		if len(legal) == 0 {
			t.Fatal("neither seat has a legal action")
		}
		action := wireActionFromView(legal[0].(map[string]any))
		seqBefore := host.store.Sequence(sess)

		answered := make(chan actionAnswer, 1)
		go func() {
			resp, out := actor.act(action)
			answered <- actionAnswer{resp, out}
		}()

		waitForActionSeq(t, host.store, sess, seqBefore)
		assertNoAnswer(t, answered)
		start := time.Now()
		guest.get("/api/rooms/" + guest.code)
		polled := time.Since(start)
		if polled > 50*time.Millisecond {
			t.Fatalf("a poll waited %v while a room action waited for its snapshot", polled)
		}
		release()
		got := <-answered
		if got.resp.StatusCode != http.StatusOK || got.out["state"] == nil {
			t.Fatalf("the room action answered %d %v, want 200 with a board", got.resp.StatusCode, got.out)
		}
		t.Logf("room action: poll answered in %v while the action waited", polled)
	})

	// The solo action is the same promise on a different path: Store.Apply, not ApplyFor.
	// Both action paths have been queued since the 1.1.0 write queue, so each restores the
	// pre-1.1.0 promise and needs its own parked-writer control.
	t.Run("solo action", func(t *testing.T) {
		c := newRoomClient(t)
		resp, out := c.do(http.MethodPost, "/api/sessions", map[string]any{"theme": "official"}, false)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create solo session: %d %v", resp.StatusCode, out)
		}
		id, _ := out["sessionId"].(string)
		sess, ok := c.store.Get(id)
		if !ok {
			t.Fatalf("solo session %q missing", id)
		}
		if !c.store.drainWrites(sess) {
			t.Fatal("the create writes did not drain")
		}
		park := parkNextWrite(c.store)
		var once sync.Once
		release := func() { once.Do(func() { close(park.release) }) }
		defer release()
		sess.mu.Lock()
		c.store.enqueuePersistLocked(sess)
		sess.mu.Unlock()
		park.waitEntered(t)

		view := c.get("/api/sessions/" + id)
		legal, _ := view["state"].(map[string]any)["legal"].([]any)
		if len(legal) == 0 {
			t.Fatal("the solo board offers no legal action")
		}
		action := wireActionFromView(legal[0].(map[string]any))
		seqBefore := c.store.Sequence(sess)

		answered := make(chan actionAnswer, 1)
		go func() {
			resp, out := c.do(http.MethodPost, "/api/sessions/"+id+"/actions", map[string]any{
				"actionId": "confirm-solo-action", "expectedSeq": seqBefore, "action": action,
			}, false)
			answered <- actionAnswer{resp, out}
		}()

		waitForActionSeq(t, c.store, sess, seqBefore)
		assertNoAnswer(t, answered)
		start := time.Now()
		c.get("/api/sessions/" + id)
		polled := time.Since(start)
		if polled > 50*time.Millisecond {
			t.Fatalf("a poll waited %v while a solo action waited for its snapshot", polled)
		}
		release()
		got := <-answered
		if got.resp.StatusCode != http.StatusOK || got.out["state"] == nil {
			t.Fatalf("the solo action answered %d %v, want 200 with a board", got.resp.StatusCode, got.out)
		}
		t.Logf("solo action: poll answered in %v while the action waited", polled)
	})
}

// TestActionNoAnswerControlStartsAfterApply is the P2 control's own test. Holding
// sess.mu keeps the action from being applied while the old 20 ms window runs out:
// a check made then proves only that a descheduled request has not answered yet.
// Releasing the lock and waiting for the sequence makes the check about the write,
// not about the scheduler.
func TestActionNoAnswerControlStartsAfterApply(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("deal the table: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	if !host.store.drainWrites(sess) {
		t.Fatal("the deal writes did not drain")
	}
	park := parkNextWrite(host.store)
	var once sync.Once
	release := func() { once.Do(func() { close(park.release) }) }
	defer release()
	sess.mu.Lock()
	host.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	park.waitEntered(t)

	actor := host
	room := host.get("/api/rooms/" + host.code)
	legal, _ := room["state"].(map[string]any)["legal"].([]any)
	if len(legal) == 0 {
		actor = &guest
		room = guest.get("/api/rooms/" + guest.code)
		legal, _ = room["state"].(map[string]any)["legal"].([]any)
	}
	if len(legal) == 0 {
		t.Fatal("neither seat has a legal action")
	}
	action := wireActionFromView(legal[0].(map[string]any))
	seqBefore := host.store.Sequence(sess)

	answered := make(chan actionAnswer, 1)
	// The session lock is the gate the request must pass before it can apply. While
	// it is held, even a full old-style window cannot make the action reach its write.
	sess.mu.Lock()
	go func() {
		resp, out := actor.act(action)
		answered <- actionAnswer{resp, out}
	}()
	<-time.After(20 * time.Millisecond)
	if sess.Seq != seqBefore {
		t.Fatalf("the action applied while the request was gated: seq %d, want %d", sess.Seq, seqBefore)
	}
	sess.mu.Unlock()

	// The new check starts here, after the action has definitely applied.
	waitForActionSeq(t, host.store, sess, seqBefore)
	assertNoAnswer(t, answered)
	release()
	got := <-answered
	if got.resp.StatusCode != http.StatusOK || got.out["state"] == nil {
		t.Fatalf("the released action answered %d %v, want 200 with a board", got.resp.StatusCode, got.out)
	}
}

// TestCreateWaitsForItsSnapshot covers the two create sites the table above cannot reach:
// its subject session has to exist before the table runs, and a create is what makes one.
// The store starts empty, so the new session's snapshot is the first write the writer is
// asked for — parking it parks the very write the answer must wait for. A create that
// regressed to a queued snapshot answers with an id while nothing is on disk.
func TestCreateWaitsForItsSnapshot(t *testing.T) {
	cases := []struct {
		name string
		call func(*Store) (*Session, error)
	}{
		{"room", func(store *Store) (*Session, error) {
			sess, _, _, err := store.CreateRoom("simple", engine.DefaultRules(), false, "CREATE-CONFIRM")
			return sess, err
		}},
		{"solo", func(store *Store) (*Session, error) {
			return store.Create("CREATE-SOLO-CONFIRM", "official", engine.DefaultRules())
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServer(t)
			park := parkNextWrite(srv.store)
			type result struct {
				sess *Session
				err  error
			}
			created := make(chan result, 1)
			go func() {
				sess, err := tc.call(srv.store)
				created <- result{sess, err}
			}()
			park.waitEntered(t)
			select {
			case got := <-created:
				close(park.release)
				t.Fatalf("the create answered (err %v) before its snapshot landed", got.err)
			case <-time.After(20 * time.Millisecond):
			}
			close(park.release)
			var got result
			select {
			case got = <-created:
			case <-time.After(5 * time.Second):
				t.Fatal("the create did not answer after its snapshot landed")
			}
			if got.err != nil {
				t.Fatalf("create: %v", got.err)
			}

			// No FlushWrites here: the create's own answer is the promise.
			raw, err := os.ReadFile(srv.store.sessionPath(got.sess.ID))
			if err != nil {
				t.Fatalf("session file after a confirmed create: %v", err)
			}
			var onDisk Session
			if err := json.Unmarshal(raw, &onDisk); err != nil {
				t.Fatalf("session file: %v", err)
			}
			if want := srv.store.Sequence(got.sess); onDisk.Seq != want {
				t.Fatalf("disk seq %d, memory seq %d — the create answered before its snapshot", onDisk.Seq, want)
			}
		})
	}
}

// TestFullQueueDropsQueuedWriteWithoutHoldingTheLock pins the latency side of a full
// queue. A queued snapshot is dropped immediately and marks the session degraded; it
// must never sit under sess.mu for writeEnqueueTimeout waiting for a slow disk. The log
// capture goes through Options.Logger, so the drop has no operator trace if New stops
// wiring the store's logf.
func TestFullQueueDropsQueuedWriteWithoutHoldingTheLock(t *testing.T) {
	logs := &lockedLogBuffer{}
	srv := newTestServerWithOptions(t, Options{DataDir: t.TempDir(), Logger: log.New(logs, "", 0)})
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "FULL-QUEUE")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if !srv.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}
	park := parkNextWrite(srv.store)
	// Park the writer with one job so it cannot drain the queue while it is filled.
	sess.mu.Lock()
	srv.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	park.waitEntered(t)

	sess.mu.Lock()
	done := sess.writerDone
	for i := 0; i < writeQueueDepth; i++ {
		srv.store.enqueuePersistLocked(sess)
	}
	before := len(sess.outq)
	started := time.Now()
	srv.store.enqueuePersistLocked(sess)
	took := time.Since(started)
	after, degraded := len(sess.outq), sess.degraded
	sess.mu.Unlock()

	if before != writeQueueDepth {
		t.Fatalf("queue had %d jobs before the drop, want %d", before, writeQueueDepth)
	}
	if after != before || !degraded {
		t.Fatalf("a full queue kept %d jobs (before %d) and degraded=%t, want a dropped job and degraded", after, before, degraded)
	}
	if took > time.Second {
		t.Fatalf("a queued write held the session lock for %v on a full queue", took)
	}
	t.Logf("full queue: queued write dropped in %v, session degraded", took)

	close(park.release)
	if !srv.store.drainWrites(sess) {
		t.Fatal("the released writer did not drain the queued jobs")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the drained writer did not exit")
	}
	got := logs.writeQueueLines()
	if len(got) != 1 {
		t.Fatalf("a dropped queued write logged %d lines, want 1: %q", len(got), got)
	}
	if !strings.Contains(got[0], "full, queued write dropped") {
		t.Fatalf("the drop log line lost its reason: %q", got[0])
	}
	if !strings.Contains(got[0], sess.ID) {
		t.Fatalf("the drop log line did not name session %s: %q", sess.ID, got[0])
	}
}

// TestFlushWritesRepairsADroppedSnapshot: the drop policy discards a queued snapshot when
// the queue is full, and the state that snapshot described exists in no job at all. Shutdown
// is the last chance to write it, so FlushWrites enqueues one fresh snapshot per live session
// before it drains. Without that, the file keeps the newest state that fit in the queue, not
// the newest state — and the only signal of the loss is `degraded`, which no client reads.
func TestFlushWritesRepairsADroppedSnapshot(t *testing.T) {
	srv := newTestServer(t)
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "FLUSH-REPAIR")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if !srv.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}
	park := parkNextWrite(srv.store)
	// Park the writer so the queue fills to its bound instead of draining under it.
	sess.mu.Lock()
	srv.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	park.waitEntered(t)

	sess.mu.Lock()
	for i := 0; i < writeQueueDepth; i++ {
		srv.store.enqueuePersistLocked(sess)
	}
	// The newest state is the one a full queue drops: it is in memory and in no job.
	sess.Seq++
	sess.UpdatedAt = time.Now()
	srv.store.enqueuePersistLocked(sess)
	newest, degraded, depth := sess.Seq, sess.degraded, len(sess.outq)
	sess.mu.Unlock()
	if depth != writeQueueDepth || !degraded {
		t.Fatalf("queue %d deep, degraded=%t: the newest snapshot was not the one dropped", depth, degraded)
	}
	close(park.release)
	if !srv.store.drainWrites(sess) {
		t.Fatal("the released writer did not drain")
	}

	// The loss is real: with the writer stopped, the file holds the newest state that fit.
	if got := sessionSeqOnDisk(t, srv.store, sess); got == newest {
		t.Fatalf("disk seq %d is the newest state; the drop lost nothing, so this test proves nothing", got)
	}
	srv.store.FlushWrites()
	if got := sessionSeqOnDisk(t, srv.store, sess); got != newest {
		t.Fatalf("after FlushWrites the file holds seq %d, want %d: the dropped snapshot was not repaired", got, newest)
	}
}

// TestFlushWritesRepairsWhenQueueIsStillFull exercises the real shutdown case that
// TestFlushWritesRepairsADroppedSnapshot masked by draining first: the queue is still at
// writeQueueDepth when FlushWrites runs, so a naive enqueuePersistLocked would itself be
// dropped and never reach the disk.
func TestFlushWritesRepairsWhenQueueIsStillFull(t *testing.T) {
	srv := newTestServer(t)
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "FLUSH-FULL")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if !srv.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}
	park := parkNextWrite(srv.store)
	sess.mu.Lock()
	srv.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	park.waitEntered(t)

	sess.mu.Lock()
	for i := 0; i < writeQueueDepth; i++ {
		srv.store.enqueuePersistLocked(sess)
	}
	sess.Seq++
	sess.UpdatedAt = time.Now()
	srv.store.enqueuePersistLocked(sess)
	newest, degraded, depth := sess.Seq, sess.degraded, len(sess.outq)
	sess.mu.Unlock()
	if depth != writeQueueDepth || !degraded {
		t.Fatalf("queue %d deep, degraded=%t: the newest snapshot was not dropped", depth, degraded)
	}

	var releaseOnce sync.Once
	srv.store.drainWaitHook = func(*Session) {
		releaseOnce.Do(func() { close(park.release) })
	}
	t.Cleanup(func() { srv.store.drainWaitHook = nil })

	// No drainWrites here: the queue is still 256 deep when FlushWrites enters.
	srv.store.FlushWrites()
	if got := sessionSeqOnDisk(t, srv.store, sess); got != newest {
		t.Fatalf("after FlushWrites on a full queue the file holds seq %d, want %d: recovery snapshot was dropped", got, newest)
	}
}

// TestDroppedSnapshotTellsTheSeatAndTheNextSnapshotClearsIt is the player-facing half of the
// drop policy (T2.4). A queued snapshot dropped on a full queue leaves the saved file behind,
// and until now nothing told the player. The seat's projection now carries StateBehind, the
// frame and the room answer carry it as `stateBehind`, a spectator is never told (it holds no
// seat), and only a snapshot enqueued after the drop clears it — the snapshots already queued
// when the drop happened describe an older state and must not pass for the repair.
func TestDroppedSnapshotTellsTheSeatAndTheNextSnapshotClearsIt(t *testing.T) {
	srv := newTestServer(t)
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "BEHIND-SEAT")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if !srv.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}
	if p := srv.store.ProjectFor(sess, 0); p.StateBehind {
		t.Fatal("a fresh room is reported as behind")
	}

	park := parkNextWrite(srv.store)
	sess.mu.Lock()
	srv.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	park.waitEntered(t)

	sess.mu.Lock()
	for i := 0; i < writeQueueDepth; i++ {
		srv.store.enqueuePersistLocked(sess)
	}
	// The newest state is the one the full queue drops: it is in memory and in no job.
	sess.Seq++
	sess.UpdatedAt = time.Now()
	srv.store.enqueuePersistLocked(sess)
	depth, drops := len(sess.outq), sess.snapshotDrops
	sess.mu.Unlock()
	if depth != writeQueueDepth || drops != 1 {
		t.Fatalf("queue %d deep, snapshotDrops=%d: the newest snapshot was not the one dropped", depth, drops)
	}

	seat := srv.store.ProjectFor(sess, 0)
	if !seat.StateBehind {
		t.Fatal("a dropped snapshot left the seat's projection claiming the saved state is current")
	}
	if got := statePayload(seat, 0, ""); got["stateBehind"] != true {
		t.Fatalf("the state frame does not carry stateBehind: %v", got)
	}

	// A spectator has no seat and is not owed the table's save state.
	sess.mu.Lock()
	spectator := srv.store.projectLocked(sess, -1, true, -1, time.Now())
	sess.mu.Unlock()
	if spectator.StateBehind {
		t.Fatal("a spectator projection carries the seat's saved-state warning")
	}
	if _, ok := statePayload(spectator, -1, "")["stateBehind"]; ok {
		t.Fatal("a spectator frame carries stateBehind")
	}

	// The 256 snapshots that were already queued when the drop happened land, and the file
	// they leave is older than the state the dropped snapshot described: they are not the
	// repair, so the warning must survive them.
	close(park.release)
	if !srv.store.drainWrites(sess) {
		t.Fatal("the released writer did not drain the queued jobs")
	}
	if p := srv.store.ProjectFor(sess, 0); !p.StateBehind {
		t.Fatal("a snapshot queued before the drop cleared the warning: the saved file is still behind")
	}

	// The next snapshot is the write that catches the file up.
	sess.mu.Lock()
	srv.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	if !srv.store.drainWrites(sess) {
		t.Fatal("the recovery snapshot did not drain")
	}
	if p := srv.store.ProjectFor(sess, 0); p.StateBehind {
		t.Fatal("the snapshot that caught the file up did not clear the warning")
	}
	if _, ok := statePayload(srv.store.ProjectFor(sess, 0), 0, "")["stateBehind"]; ok {
		t.Fatal("a caught-up state frame still carries stateBehind")
	}
}

// TestOutOfTurnRefusalCarriesTheSavedStateWarning is the refusal half of that same claim
// (T2.4a P2-1): the commonest co-op refusal is a tap out of turn, and the browser repairs
// its board from the refusal's body (app.js actRoom → adopt). The body therefore has to
// carry stateBehind like every other seat answer: adopt() reads an absent flag as "caught
// up", so the repair itself used to erase a true warning.
func TestOutOfTurnRefusalCarriesTheSavedStateWarning(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	guest := *host
	guest.join()
	host.start()
	sess, ok := host.store.ByCode(host.code)
	if !ok {
		t.Fatal("the room does not resolve by code")
	}

	// Put the file behind the way TestDroppedSnapshotTellsTheSeatAndTheNextSnapshotClearsIt
	// does: park the writer, fill the queue, then let the newest snapshot be the one the
	// full queue drops.
	park := parkNextWrite(host.store)
	t.Cleanup(func() { close(park.release) })
	sess.mu.Lock()
	host.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	park.waitEntered(t)
	sess.mu.Lock()
	for i := 0; i < writeQueueDepth; i++ {
		host.store.enqueuePersistLocked(sess)
	}
	sess.Seq++
	sess.UpdatedAt = time.Now()
	host.store.enqueuePersistLocked(sess)
	drops := sess.snapshotDrops
	sess.mu.Unlock()
	if drops != 1 {
		t.Fatalf("snapshotDrops = %d, want 1: the newest snapshot was not the one dropped", drops)
	}

	// Seat 1 taps while seat 0 has the turn: refused with the board to repair from, and with
	// the warning that repair must not clear.
	resp, out := guest.act(map[string]any{"type": "yield"})
	if resp.StatusCode != http.StatusForbidden || out["error"] != "not_your_turn" {
		t.Fatalf("out-of-turn action: %d %v, want 403 not_your_turn", resp.StatusCode, out)
	}
	if out["state"] == nil || out["seq"] == nil {
		t.Fatalf("the refusal body lost the repair state: %v", out)
	}
	if out["stateBehind"] != true {
		t.Fatalf("stateBehind = %v in an out-of-turn refusal: adopting this body clears a true warning", out["stateBehind"])
	}
}

// TestRoomAnswerSpellsTheSavedStateFlagTheBrowserReads pins the wire key T2.4b's review
// found unasserted: the flag was checked on the projection and on the stream payload,
// never on the room answer's JSON, so renaming the `json` tag left every test green while
// every seat answer stopped carrying the key the browser reads (coop.js adopt sets
// coop.stateBehind from an answer's `stateBehind`).
func TestRoomAnswerSpellsTheSavedStateFlagTheBrowserReads(t *testing.T) {
	raw, err := json.Marshal(roomResponse{Code: "ABCDE", Seat: 0, Seq: 7, StateBehind: true})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if wire["stateBehind"] != true {
		t.Fatalf("the room answer spells the flag as %v, want stateBehind=true: the browser reads that key", wire)
	}
}

// TestActionAnswerDoesNotCallItsOwnSnapshotBehind is T2.4b's ordering half. An action's
// answer is a projection taken after its confirmed snapshot has landed, so it must not
// say the saved state is behind. If the writer records snapshotLanded below the
// confirmation send, the waiter is released first and the answer says "behind" about the
// write it just landed.
//
// The store is drained once as SETUP, to let the 256 jobs that were queued before the drop
// land: they do not repair anything (their gap is below the drop, which is asserted before
// the action). Nothing drains the store after ApplyFor; its own confirmed write is the
// only thing that clears the flag, which is the ordering under test.
func TestActionAnswerDoesNotCallItsOwnSnapshotBehind(t *testing.T) {
	host := newRoomClient(t)
	// The hook is installed before this store has a session, because it is a field the
	// session's writer goroutine reads: setting it on a live store races the writer for the
	// 256 jobs the setup below leaves queued (that race failed the -race gate). For the same
	// reason it is never cleared here -- a cleanup write would race the writer the test still
	// has running -- so it stays on a store only this test holds.
	//
	// The record is taken at the release instant and only for a CONFIRMED snapshot: the
	// writer stamps sess.snapshotLanded before it releases the waiter, so the value read
	// there is what an answer built from the wait sees. The action's own snapshot is the last
	// confirmed one released, so the last record is the one under test. It is atomic because
	// the writer goroutine records it and this goroutine reads it: a plain int here was the
	// second half of the same defect.
	var landedAtRelease atomic.Int64
	landedAtRelease.Store(-1)
	// snapLanded is the live ordering field; snapshotLanded above no longer decides anything.
	// The guard watches both, so moving the snapLanded update below the waiter release cannot
	// pass by only keeping the legacy counter in place (review finding, 2026-11-30).
	var snapLandedAtRelease atomic.Int64
	snapLandedAtRelease.Store(-1)
	var releasedSnapNo atomic.Int64
	releasedSnapNo.Store(-1)
	host.store.beforeDoneHook = func(s *Session, job writeJob) {
		if job.done == nil || job.kind != writeSessionFile {
			return
		}
		s.mu.Lock()
		landedAtRelease.Store(s.snapshotLanded)
		snapLandedAtRelease.Store(s.snapLanded)
		s.mu.Unlock()
		releasedSnapNo.Store(job.snapNo)
	}
	host.createRoom("simple")
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	if !host.store.drainWrites(sess) {
		t.Fatal("the deal's write did not drain")
	}

	// Put the saved file behind exactly as TestDroppedSnapshotTellsTheSeatAndTheNextSnapshotClearsIt
	// does: park the writer, fill the queue, and make the newest snapshot the one dropped.
	park := parkNextWrite(host.store)
	var once sync.Once
	release := func() { once.Do(func() { close(park.release) }) }
	t.Cleanup(release)
	sess.mu.Lock()
	host.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	park.waitEntered(t)

	sess.mu.Lock()
	for i := 0; i < writeQueueDepth; i++ {
		host.store.enqueuePersistLocked(sess)
	}
	sess.Seq++
	sess.UpdatedAt = time.Now()
	host.store.enqueuePersistLocked(sess)
	drops := sess.snapshotDrops
	seat := sess.Game.ActiveSeat
	if sess.Game.SeatChoice != nil {
		seat = sess.Game.SeatChoice.By
	}
	legal := engine.LegalActions(&sess.Game)
	sess.mu.Unlock()
	if drops != 1 {
		t.Fatalf("snapshotDrops = %d, want 1: the newest snapshot was not the one dropped", drops)
	}
	if len(legal) == 0 {
		t.Fatal("no legal action to apply")
	}

	release()
	if !host.store.drainWrites(sess) {
		t.Fatal("the queued setup write did not drain")
	}
	if p := host.store.ProjectFor(sess, seat); !p.StateBehind {
		t.Fatal("the setup's drain repaired the drop, so the action is not under test")
	}

	// The writer records the repair before it releases the confirmed waiter; that is what
	// lets the answer built from the wait see it, and it is what the hook above reads. Not
	// reading sess.snapshotLanded after ApplyFor returns is the point: that read races the
	// writer for sess.mu, which is how the ordering could be changed without a test
	// noticing (T2.4b).
	//
	// No drain from here: ApplyFor waits for its own confirmed snapshot, and that write
	// alone must be what clears the warning.
	if _, _, _, err := host.store.ApplyFor(sess, seat, "", -1, legal[0]); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if at := landedAtRelease.Load(); at != drops {
		t.Fatalf("the confirmed waiter was released with snapshotLanded = %d, want %d: the answer can call the write it just landed behind", at, drops)
	}
	if got, no := snapLandedAtRelease.Load(), releasedSnapNo.Load(); no >= 0 && got < no {
		t.Fatalf("the confirmed waiter was released with snapLanded = %d, want at least its own snapNo %d: the live ordering field can call the write it just landed behind", got, no)
	}
	if p := host.store.ProjectFor(sess, seat); p.StateBehind {
		t.Fatal("the action's answer calls the table behind after its own snapshot landed")
	}
}

func sessionSeqOnDisk(t *testing.T, store *Store, sess *Session) int {
	t.Helper()
	raw, err := os.ReadFile(store.sessionPath(sess.ID))
	if err != nil {
		t.Fatalf("session file: %v", err)
	}
	var onDisk Session
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatalf("session file: %v", err)
	}
	return onDisk.Seq
}

// TestConfirmedWaitReturnsErrorWhenDrainTimesOut is the bound on a confirmed write. A
// writer parked in the filesystem is abandoned by drainWrites at drainTimeout; the
// confirmed caller behind it must then return a failure rather than wait on a job the
// writer may never finish. The error is what keeps a handler from answering as if the
// board it just handed out were durable.
func TestConfirmedWaitReturnsErrorWhenDrainTimesOut(t *testing.T) {
	srv := newTestServer(t)
	srv.store.drainTimeout = 50 * time.Millisecond
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "WAIT-BOUND")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	// The create's confirmed write must be finished before the park is installed.
	if !srv.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}
	park := parkNextWrite(srv.store)

	// A queued job occupies the writer; the confirmed job is enqueued behind it.
	sess.mu.Lock()
	srv.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	park.waitEntered(t)
	sess.mu.Lock()
	sess.Seq++
	wait := srv.store.persistConfirmedLocked(sess)
	done := sess.writerDone
	sess.mu.Unlock()

	// The handler is already waiting when the drain gives up on its writer.
	answered := make(chan error, 1)
	go func() { answered <- wait.wait() }()
	started := time.Now()
	if srv.store.drainWrites(sess) {
		t.Fatal("drain finished while the writer was parked")
	}
	select {
	case err := <-answered:
		if err == nil || !errors.Is(err, errWriteWaitTimeout) {
			t.Fatalf("confirmed wait = %v after the drain gave up, want %v", err, errWriteWaitTimeout)
		}
		if took := time.Since(started); took > time.Second {
			t.Fatalf("confirmed wait returned after %v, well past the %s drain bound", took, srv.store.drainTimeout)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a confirmed write waited forever after its drain timed out")
	}

	// Let the abandoned writer finish so the test's temp dir is not removed under it.
	close(park.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the released writer did not exit")
	}
	srv.store.drainTimeout = time.Second
}

// TestTimedOutConfirmedWriteIsA503WithNoBoard is the HTTP half of the bound: a route whose
// confirmed write cannot land answers 5xx with a code a player can retry on, and never hands
// out the credential or the board it could not make durable. Before the case in
// statusForRoomError it answered 400 with the raw error text — and a real filesystem failure
// reaches the waiter as the writer's own error, data-dir path and all (R2-2, R2-5).
func TestTimedOutConfirmedWriteIsA503WithNoBoard(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	sess := mustSession(t, host)
	// The create's confirmed write must be finished before the park is installed.
	if !host.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}
	host.store.drainTimeout = 50 * time.Millisecond
	t.Cleanup(func() { host.store.drainTimeout = time.Second })
	park := parkNextWrite(host.store)

	// A queued job parks the writer; /ready's confirmed job is enqueued behind it, and its
	// waiter gives up once the store's drain bound expires.
	sess.mu.Lock()
	host.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	park.waitEntered(t)

	resp, out := host.do(http.MethodPost, "/api/rooms/"+host.code+"/ready", map[string]any{"ready": true}, true)
	close(park.release)

	if resp.StatusCode < 500 {
		t.Fatalf("/ready answered %d after its confirmed write timed out, want 5xx: %v", resp.StatusCode, out)
	}
	if _, ok := out["token"]; ok {
		t.Fatalf("a timed-out write still handed out a seat token: %v", out)
	}
	if _, ok := out["state"]; ok {
		t.Fatalf("a timed-out write still handed out a board: %v", out)
	}
	if out["error"] != "log_unavailable" {
		t.Fatalf("error = %v, want the retryable log_unavailable code", out["error"])
	}
}

// TestConfirmedWriteTimeoutLogsOnceAndLeaksNoPath pins the operator half of a timed-out
// confirmed write: the client gets the redacted log_unavailable code with no data-dir path,
// while the server log keeps the session id and the deadline that ended the wait. One
// timed-out wait logs one line. The logger comes through Options, not store.logf, so this
// test fails when New stops wiring the store.
func TestConfirmedWriteTimeoutLogsOnceAndLeaksNoPath(t *testing.T) {
	logs := &lockedLogBuffer{}
	host := newRoomClientWithOptions(t, Options{DataDir: t.TempDir(), Logger: log.New(logs, "", 0)})
	host.createRoom("simple")
	sess := mustSession(t, host)
	if !host.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}
	host.store.drainTimeout = 50 * time.Millisecond
	t.Cleanup(func() { host.store.drainTimeout = time.Second })

	park := parkNextWrite(host.store)

	// A queued job parks the writer; /ready's confirmed job is enqueued behind it, and its
	// waiter gives up once the store's drain bound expires.
	sess.mu.Lock()
	host.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	park.waitEntered(t)

	req, err := http.NewRequest(http.MethodPost, host.srv.URL+"/api/rooms/"+host.code+"/ready", strings.NewReader(`{"ready":true}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Regicide-Seat", fmt.Sprintf("%d:%s", host.seat, host.token))
	resp, err := host.srv.Client().Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	close(park.release)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if resp.StatusCode < 500 {
		t.Fatalf("/ready answered %d after its confirmed write timed out, want 5xx: %s", resp.StatusCode, raw)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("invalid json %q: %v", raw, err)
	}
	if out["error"] != "log_unavailable" {
		t.Fatalf("error = %v, want log_unavailable (body %s)", out["error"], raw)
	}
	if strings.Contains(string(raw), host.store.dir) {
		t.Fatalf("the client body leaked the data dir %q: %s", host.store.dir, raw)
	}

	got := logs.writeQueueLines()
	if len(got) != 1 {
		t.Fatalf("a timed-out confirmed write logged %d lines, want exactly 1: %q", len(got), got)
	}
	if !strings.Contains(got[0], sess.ID) {
		t.Fatalf("the timeout log line does not name session %s: %q", sess.ID, got[0])
	}
	if !strings.Contains(got[0], "deadline") {
		t.Fatalf("the timeout log line dropped the deadline detail: %q", got[0])
	}
}

// assertRedactedWriteFailureBody checks the write-path 5xx body a client may see: a code
// it can retry on, and neither the data directory nor a token or a board.
func assertRedactedWriteFailureBody(t *testing.T, status int, raw []byte, dir string) {
	t.Helper()
	body := string(raw)
	if status < 500 {
		t.Fatalf("answered %d (%s), want 5xx", status, body)
	}
	if strings.Contains(body, dir) {
		t.Fatalf("leaked data dir %q in body: %s", dir, body)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("invalid json %q: %v", body, err)
	}
	if _, ok := out["token"]; ok || strings.Contains(body, `"token"`) {
		t.Fatalf("leaked token: %s", body)
	}
	if _, ok := out["state"]; ok || strings.Contains(body, `"state"`) {
		t.Fatalf("leaked state: %s", body)
	}
	if out["error"] != "log_unavailable" {
		t.Fatalf("error = %v, want log_unavailable (body %s)", out["error"], body)
	}
}

// TestActionWriteFailureIsRedacted is the action paths' half of the write-error redaction:
// both actions now wait for their snapshot, so a genuine write failure must answer 5xx
// through the write-path mapper, never 400 with err.Error() and the data-dir path (T2.2d
// P2-2), and never hand out a token or a board. It drives the real routes, so it also
// proves the promoted wait reaches that mapper.
func TestActionWriteFailureIsRedacted(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("deal the table: %d %v", resp.StatusCode, out)
	}
	room := mustSession(t, host)
	if !host.store.drainWrites(room) {
		t.Fatal("the deal writes did not drain")
	}
	createResp, createOut := host.do(http.MethodPost, "/api/sessions", map[string]any{"theme": "official"}, false)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create solo session: %d %v", createResp.StatusCode, createOut)
	}
	soloID, _ := createOut["sessionId"].(string)
	solo, ok := host.store.Get(soloID)
	if !ok {
		t.Fatalf("solo session %q missing", soloID)
	}
	if !host.store.drainWrites(solo) {
		t.Fatal("the solo create writes did not drain")
	}

	// Every later write fails the way a filesystem failure does: the error carries the
	// data-directory path.
	host.store.writeFile = func(path string, _ []byte) error {
		return &os.PathError{Op: "open", Path: path, Err: os.ErrPermission}
	}
	post := func(path, seat string, body any) (int, []byte) {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		req, err := http.NewRequest(http.MethodPost, host.srv.URL+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if seat != "" {
			req.Header.Set("X-Regicide-Seat", seat)
		}
		resp, err := host.srv.Client().Do(req)
		if err != nil {
			t.Fatalf("do: %v", err)
		}
		defer resp.Body.Close()
		out, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		return resp.StatusCode, out
	}

	// The room action's answer would carry the acting seat's board.
	actor := host
	view := host.get("/api/rooms/" + host.code)
	legal, _ := view["state"].(map[string]any)["legal"].([]any)
	if len(legal) == 0 {
		actor = &guest
		view = guest.get("/api/rooms/" + guest.code)
		legal, _ = view["state"].(map[string]any)["legal"].([]any)
	}
	if len(legal) == 0 {
		t.Fatal("neither seat has a legal action")
	}
	status, raw := post("/api/rooms/"+host.code+"/actions",
		fmt.Sprintf("%d:%s", actor.seat, actor.token),
		map[string]any{
			"actionId": "fail-room-action", "expectedSeq": int(view["seq"].(float64)),
			"action": wireActionFromView(legal[0].(map[string]any)),
		})
	assertRedactedWriteFailureBody(t, status, raw, host.store.dir)

	// The solo action makes the same promise through Store.Apply instead of ApplyFor.
	soloView := host.get("/api/sessions/" + soloID)
	soloLegal, _ := soloView["state"].(map[string]any)["legal"].([]any)
	if len(soloLegal) == 0 {
		t.Fatal("the solo board offers no legal action")
	}
	status, raw = post("/api/sessions/"+soloID+"/actions", "",
		map[string]any{
			"actionId": "fail-solo-action", "expectedSeq": int(soloView["seq"].(float64)),
			"action": wireActionFromView(soloLegal[0].(map[string]any)),
		})
	assertRedactedWriteFailureBody(t, status, raw, host.store.dir)
}

// TestFailedWriteReturns5xxWithoutLeakingPath pins the real-failure half: when
// Store.writeFile returns an OS error carrying the data-directory path, confirmed room
// and create routes must answer 5xx with a generic code and never leak the path, a
// seat token or a board state.
func TestFailedWriteReturns5xxWithoutLeakingPath(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	sess := mustSession(t, host)
	if !host.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}
	host.store.writeFile = func(path string, _ []byte) error {
		return &os.PathError{Op: "open", Path: path, Err: os.ErrPermission}
	}

	cases := []struct {
		name     string
		path     string
		body     string
		withSeat bool
	}{
		{"join", "/api/rooms/" + host.code + "/join", "", false},
		{"ready", "/api/rooms/" + host.code + "/ready", `{"ready":true}`, true},
		{"create room", "/api/rooms", `{"theme":"simple"}`, false},
		{"create solo", "/api/sessions", `{"theme":"official"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, host.srv.URL+tc.path, strings.NewReader(tc.body))
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			if tc.withSeat {
				req.Header.Set("X-Regicide-Seat", fmt.Sprintf("%d:%s", host.seat, host.token))
			}
			resp, err := host.srv.Client().Do(req)
			if err != nil {
				t.Fatalf("do: %v", err)
			}
			raw, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			assertRedactedWriteFailureBody(t, resp.StatusCode, raw, host.store.dir)
		})
	}
}

// TestConfirmedWaitBoundIsADeadlineFromEnqueue pins R2-3: a confirmed write's bound is one
// deadline captured when its job was enqueued, not a clock started at wait(). Started at
// wait() it stacked on top of the enqueue: a full queue may spend writeEnqueueTimeout before
// the job is in at all, so the worst case was writeEnqueueTimeout + drainTimeout (~12 s),
// which is past the 10 s Shutdown budget main.go keeps and would exit 1 on a clean shutdown.
// The discriminating assertion is the spent deadline below: a clock started at wait() would
// hold the caller for the whole bound, so the bound here is far longer than the window the
// test allows.
func TestConfirmedWaitBoundIsADeadlineFromEnqueue(t *testing.T) {
	srv := newTestServer(t)
	const bound = 2 * time.Second
	srv.store.drainTimeout = bound
	t.Cleanup(func() { srv.store.drainTimeout = time.Second })
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "WAIT-DEADLINE")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if !srv.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}

	sess.mu.Lock()
	before := time.Now()
	wait := srv.store.persistConfirmedLocked(sess)
	after := time.Now()
	sess.mu.Unlock()
	if wait.deadline.Before(before) || wait.deadline.After(after.Add(bound)) {
		t.Fatalf("wait deadline %v is not the enqueue moment (%v..%v) plus %v", wait.deadline, before, after, bound)
	}
	if err := wait.wait(); err != nil {
		t.Fatalf("the confirmed write did not land inside its own bound: %v", err)
	}

	// A deadline the enqueue already spent answers at once, clamped to zero rather than
	// waited out from scratch at wait().
	spent := &writeWait{done: make(chan error), deadline: time.Now().Add(-time.Minute)}
	started := time.Now()
	if err := spent.wait(); !errors.Is(err, errWriteWaitTimeout) {
		t.Fatalf("a spent deadline returned %v, want %v", err, errWriteWaitTimeout)
	}
	if took := time.Since(started); took > 50*time.Millisecond {
		t.Fatalf("a spent deadline held the caller for %v, want an immediate answer: the bound must run from enqueue, not from wait()", took)
	}
}

// TestWaitPrefersLandedResultAtDeadline pins the deadline-instant tie-break: if a job has
// already written its result into done when the timer expires (for instance when remaining
// clamped to zero), wait() must report the landed result rather than errWriteWaitTimeout.
// The proof strength is the 1000-iteration loop, not any single run: both select cases are
// ready and Go picks at random, so one iteration can pass without the fix.
func TestWaitPrefersLandedResultAtDeadline(t *testing.T) {
	for i := 0; i < 1000; i++ {
		done := make(chan error, 1)
		done <- nil
		w := &writeWait{done: done, deadline: time.Now().Add(-time.Minute)}
		if err := w.wait(); err != nil {
			t.Fatalf("iteration %d: wait() on an already-landed write returned %v, want nil", i, err)
		}
	}
}

// TestConcurrentSessionWritesLoseNothing is the storm: many sessions write at once under
// -race. Every surviving file parses, its sequence is the one memory holds, and every
// replay verifies, so no acknowledged write was lost or interleaved. This is a race and
// ordering regression check, not a revert proof: the same assertions would pass pre-fix.
func TestConcurrentSessionWritesLoseNothing(t *testing.T) {
	srv := newTestServer(t)
	const sessions, moves = 16, 4
	list := make([]*Session, sessions)
	for i := range list {
		sess, err := srv.store.Create(fmt.Sprintf("STORM-SEED-%02d", i), "official", engine.DefaultRules())
		if err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
		list[i] = sess
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for i, sess := range list {
		wg.Add(1)
		go func(i int, sess *Session) {
			defer wg.Done()
			for n := 0; n < moves; n++ {
				_, state := srv.store.View(sess)
				act, ok := nextAction(state)
				if !ok {
					return // the game ended
				}
				if _, _, _, err := srv.store.Apply(sess, fmt.Sprintf("storm-%d-%d", i, n), -1, act); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					return
				}
			}
		}(i, sess)
	}
	wg.Wait()
	if firstErr != nil {
		t.Fatalf("apply: %v", firstErr)
	}
	srv.store.FlushWrites()

	for i, sess := range list {
		seq := srv.store.Sequence(sess)
		raw, err := os.ReadFile(srv.store.sessionPath(sess.ID))
		if err != nil {
			t.Fatalf("session %d file: %v", i, err)
		}
		var onDisk Session
		if err := json.Unmarshal(raw, &onDisk); err != nil {
			t.Fatalf("session %d does not parse: %v", i, err)
		}
		if onDisk.Seq != seq {
			t.Fatalf("session %d: disk seq %d, memory seq %d — a write was lost", i, onDisk.Seq, seq)
		}
		rawReplay, ok := srv.store.replayFile(sess.ID)
		if !ok {
			t.Fatalf("session %d: no replay", i)
		}
		rep, err := replay.Read(bytes.NewReader(rawReplay))
		if err != nil {
			t.Fatalf("session %d replay: %v", i, err)
		}
		if _, err := rep.Verify(); err != nil {
			t.Fatalf("session %d replay does not verify: %v", i, err)
		}
		if len(rep.Steps) != seq {
			t.Fatalf("session %d replay has %d steps for seq %d", i, len(rep.Steps), seq)
		}
	}
}

// TestALostOlderSnapshotDoesNotKeepTheSeatBehind is the revert proof for the
// enqueue-sequence flag: a snapshot whose write fails inside the writer increments the
// loss count AFTER both snapshots captured the same enqueue gap, so under the old drop-count
// comparison (snapshotLanded < snapshotDrops) a newer snapshot landing could not clear a loss
// it was never behind on, while the sequence comparison (snapLanded < snapLost) clears it.
// The discriminating property is the shared gap: both snapshots are queued before either
// write is attempted, so both capture gap 0; the older is lost (drops 1) and the newer lands
// with a higher sequence, which reads current under the new flag and behind under the old one.
func TestALostOlderSnapshotDoesNotKeepTheSeatBehind(t *testing.T) {
	srv := newTestServer(t)
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "LOST-OLDER")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if !srv.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}
	if p := srv.store.ProjectFor(sess, 0); p.StateBehind {
		t.Fatal("a fresh room is reported as behind")
	}

	// Park the writer so nothing is attempted yet: the loss below must land after both
	// snapshots are queued, which is what gives them equal gaps.
	park := parkNextWrite(srv.store)

	// Fail exactly one snapshot job, both of its writer attempts: the first writeSessionFile
	// sequence seen is the older snapshot's, and every attempt carrying it fails. Replay jobs
	// are never failed, and no later snapshot is failed, so the newer snapshot still lands.
	var lostSnap atomic.Int64
	lostSnap.Store(-1)
	var failedJobs atomic.Int64
	srv.store.writeFailHook = func(_ *Session, job writeJob) error {
		if job.kind != writeSessionFile {
			return nil
		}
		if lostSnap.CompareAndSwap(-1, job.snapNo) {
			failedJobs.Add(1)
		}
		if job.snapNo == lostSnap.Load() {
			return errors.New("writeFailHook: injected loss of the older snapshot")
		}
		return nil
	}

	sess.mu.Lock()
	srv.store.enqueuePersistLocked(sess) // snapshot A: the older one, lost below
	srv.store.enqueuePersistLocked(sess) // snapshot B: the newer one, lands below
	sess.mu.Unlock()
	park.waitEntered(t)

	close(park.release)
	if !srv.store.drainWrites(sess) {
		t.Fatal("the released writer did not drain")
	}
	srv.store.writeFailHook = nil
	if n := failedJobs.Load(); n != 1 {
		t.Fatalf("writeFailHook failed %d snapshot jobs, want exactly 1", n)
	}
	sess.mu.Lock()
	drops := sess.snapshotDrops
	sess.mu.Unlock()
	if drops != 1 {
		t.Fatalf("snapshotDrops = %d, want 1: the older snapshot was not the one lost", drops)
	}
	if p := srv.store.ProjectFor(sess, 0); p.StateBehind {
		t.Fatal("the older snapshot was lost but a newer one landed: the seat must not be told the saved state is behind")
	}
}

// TestSoloSessionViewReportsStateBehind is Group 0 #1. A solo player was never told when their
// saved state was behind: every room answer carried stateBehind and no solo answer did. This drives
// the production path - a real loss through writeFailHook, then the session view a player reloads.
func TestSoloSessionViewReportsStateBehind(t *testing.T) {
	c := newRoomClient(t)
	resp, out := c.do(http.MethodPost, "/api/sessions", map[string]any{"theme": "official"}, false)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %v", resp.StatusCode, out)
	}
	if _, has := out["stateBehind"]; has {
		t.Fatal("a caught-up create answer carries stateBehind")
	}
	id, _ := out["sessionId"].(string)
	sess, ok := c.store.Get(id)
	if !ok {
		t.Fatalf("solo session %q missing", id)
	}
	if !c.store.drainWrites(sess) {
		t.Fatal("the create writes did not drain")
	}

	// One real loss, through the writer: the hook is installed while the writer goroutine is
	// dead (drainWrites joined it) and before the next enqueue restarts it. Both attempts at the
	// SAME snapshot must fail, because runJob retries once - failing only the first attempt lets
	// the retry land and no loss is recorded, which is exactly how this test first failed.
	var hooked sync.Mutex
	failNo := int64(-1)
	c.store.writeFailHook = func(_ *Session, job writeJob) error {
		if job.kind != writeSessionFile {
			return nil
		}
		hooked.Lock()
		defer hooked.Unlock()
		if failNo < 0 {
			failNo = job.snapNo
		}
		if job.snapNo == failNo {
			return errors.New("test: forced loss")
		}
		return nil
	}
	sess.mu.Lock()
	c.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	if !c.store.drainWrites(sess) {
		t.Fatal("the failing write did not drain")
	}
	if !c.store.StateBehind(sess) {
		t.Fatal("the forced loss did not leave the saved state behind")
	}

	view := c.get("/api/sessions/" + id)
	if view["stateBehind"] != true {
		t.Fatalf("the solo session view does not carry stateBehind: %v", view)
	}

	// The next landed write repairs it, and the flag must go.
	c.store.writeFailHook = nil
	sess.mu.Lock()
	c.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	if !c.store.drainWrites(sess) {
		t.Fatal("the repair write did not drain")
	}
	if again := c.get("/api/sessions/" + id); again["stateBehind"] != nil {
		t.Fatalf("a repaired solo session still reports stateBehind: %v", again)
	}
}

// TestTheReplayStepLandsBeforeTheSnapshotsAnswer pins the 1.1.2 write-path ruling: the
// replay step is queued before the confirmed snapshot, so a confirmed answer implies the
// step is already on disk. The queue is FIFO under sess.mu, so step-first ordering at
// enqueue is step-first ordering on disk. The writeHook records the order the writer
// attempts each job; the action's own confirmed wait is the durability point.
func TestTheReplayStepLandsBeforeTheSnapshotsAnswer(t *testing.T) {
	srv := newTestServer(t)
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "STEP-FIRST")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if _, _, err := srv.store.JoinRoom(sess); err != nil {
		t.Fatalf("join room: %v", err)
	}
	if err := srv.store.Start(sess, 0, -1); err != nil {
		t.Fatalf("start: %v", err)
	}
	if !srv.store.drainWrites(sess) {
		t.Fatal("the setup writes did not drain")
	}

	// The hook is installed on an idle store: the setup drain above joined the writer,
	// so no job is in flight while the field is set.
	var mu sync.Mutex
	var kinds []writeKind
	srv.store.writeHook = func(_ *Session, job writeJob) {
		if job.kind != writeReplayStep && job.kind != writeSessionFile {
			return
		}
		mu.Lock()
		kinds = append(kinds, job.kind)
		mu.Unlock()
	}

	sess.mu.Lock()
	seat := sess.Game.ActiveSeat
	if sess.Game.SeatChoice != nil {
		seat = sess.Game.SeatChoice.By
	}
	legal := engine.LegalActions(&sess.Game)
	sess.mu.Unlock()
	if len(legal) == 0 {
		t.Fatal("no legal action to apply")
	}

	// The room action's answer carries the board, so its snapshot is confirmed:
	// ApplyFor waits for it with the lock released.
	if _, _, _, err := srv.store.ApplyFor(sess, seat, "", -1, legal[0]); err != nil {
		t.Fatalf("apply: %v", err)
	}

	// The durability claim, read with no drain after the confirmed call returns: the
	// step must already have been attempted, because it was queued ahead of the
	// snapshot the call just waited for.
	mu.Lock()
	atReturn := append([]writeKind(nil), kinds...)
	mu.Unlock()
	stepAtReturn := false
	for _, k := range atReturn {
		if k == writeReplayStep {
			stepAtReturn = true
		}
	}
	if !stepAtReturn {
		t.Fatalf("the confirmed answer returned with no replay step recorded (kinds %v): the snapshot outlived its step", atReturn)
	}

	srv.store.drainWrites(sess)
	mu.Lock()
	got := append([]writeKind(nil), kinds...)
	mu.Unlock()
	stepAt, snapAt := -1, -1
	for i, k := range got {
		if k == writeReplayStep && stepAt < 0 {
			stepAt = i
		}
		if k == writeSessionFile && snapAt < 0 {
			snapAt = i
		}
	}
	if stepAt < 0 || snapAt < 0 {
		t.Fatalf("the action queued kinds %v, want one replay step and one snapshot", got)
	}
	if stepAt > snapAt {
		t.Fatalf("the snapshot (index %d) was attempted before the replay step (index %d): kinds %v", snapAt, stepAt, got)
	}
}

// TestFlushWritesRecoverySnapshotIsConfirmed is Group 0 #5. Shutdown's recovery snapshot
// used to be a QUEUED enqueue, so a producer that filled the 256-deep queue between the
// drain returning and the enqueue taking sess.mu dropped the repair silently, at the one
// moment the repair path exists for. It is a CONFIRMED enqueue now: a full queue is
// reported through the shutdown log line instead of dropped.
//
// The discriminating setup is a session that is still listed but whose writes are already
// suppressed (shutdown racing a delete): a queued enqueue returns silently, while the
// confirmed wait reports errSessionDeleted through the shutdown line.
func TestFlushWritesRecoverySnapshotIsConfirmed(t *testing.T) {
	logs := &lockedLogBuffer{}
	srv := newTestServerWithOptions(t, Options{DataDir: t.TempDir(), Logger: log.New(logs, "", 0)})
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "SHUTDOWN-CONFIRM")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if !srv.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}

	// Shutdown racing a delete: still listed, but no write may land for it.
	sess.mu.Lock()
	sess.deleted = true
	sess.mu.Unlock()
	srv.store.FlushWrites()

	found := false
	for _, line := range logs.lines() {
		if strings.Contains(line, "shutdown: "+sess.ID) && strings.Contains(line, "the recovery snapshot did not land") {
			found = true
		}
	}
	if !found {
		t.Fatalf("a suppressed recovery snapshot left no shutdown line, so it was dropped silently: %q", logs.lines())
	}

	// The repair path logs only a loss: a healthy shutdown lands its snapshot quietly.
	drained := &lockedLogBuffer{}
	srv2 := newTestServerWithOptions(t, Options{DataDir: t.TempDir(), Logger: log.New(drained, "", 0)})
	sess2, _, _, err := srv2.store.CreateRoom("simple", engine.DefaultRules(), false, "SHUTDOWN-QUIET")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if !srv2.store.drainWrites(sess2) {
		t.Fatal("the create write did not drain")
	}
	sess2.Seq++
	sess2.UpdatedAt = time.Now()
	srv2.store.FlushWrites()
	for _, line := range drained.lines() {
		if strings.Contains(line, "shutdown:") {
			t.Fatalf("a landed recovery snapshot still logged a shutdown line: %q", line)
		}
	}
	if got := sessionSeqOnDisk(t, srv2.store, sess2); got != sess2.Seq {
		t.Fatalf("after FlushWrites the file holds seq %d, want %d", got, sess2.Seq)
	}
}

// TestWriteFailureAfterRetryIsLogged pins the first write-path diagnostic: a job whose
// disk write fails after the one retry logs "write queue: <id> seq <n>: <err>". The
// failure is injected through writeFailHook on an idle store (the create write drained,
// so no job is in flight while the field is set), and exactly one snapshot is enqueued,
// so exactly one line names this session.
func TestWriteFailureAfterRetryIsLogged(t *testing.T) {
	logs := &lockedLogBuffer{}
	srv := newTestServerWithOptions(t, Options{DataDir: t.TempDir(), Logger: log.New(logs, "", 0)})
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "WRITE-FAIL-LOG")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if !srv.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}

	srv.store.writeFailHook = func(_ *Session, job writeJob) error {
		if job.kind != writeSessionFile {
			return nil
		}
		return errors.New("test: the disk is gone")
	}
	sess.mu.Lock()
	srv.store.enqueuePersistLocked(sess)
	seq := sess.Seq
	sess.mu.Unlock()
	if !srv.store.drainWrites(sess) {
		t.Fatal("the failing write did not drain")
	}
	srv.store.writeFailHook = nil

	sess.mu.Lock()
	degraded := sess.degraded
	sess.mu.Unlock()
	if !degraded {
		t.Fatal("a write that failed after retry left the session unmarked")
	}
	got := logs.writeQueueLines()
	if len(got) != 1 {
		t.Fatalf("a failed write logged %d lines, want exactly 1: %q", len(got), got)
	}
	if !strings.Contains(got[0], "write queue: "+sess.ID+
		" seq "+itoa(seq)+":") {
		t.Fatalf("the failure line lost its session or sequence: %q", got[0])
	}
	if !strings.Contains(got[0], "the disk is gone") {
		t.Fatalf("the failure line lost its cause: %q", got[0])
	}
}

// TestQueuedWriteDropIsLogged pins the second write-path diagnostic: a QUEUED job dropped
// on a full queue logs "write queue: <id> seq <n>: full, queued write dropped". The writer
// is parked so the queue fills instead of draining; the drop itself must not hold the
// session lock, and the line must name the session the snapshot belonged to.
func TestQueuedWriteDropIsLogged(t *testing.T) {
	logs := &lockedLogBuffer{}
	srv := newTestServerWithOptions(t, Options{DataDir: t.TempDir(), Logger: log.New(logs, "", 0)})
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "DROP-LOG")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if !srv.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}
	park := parkNextWrite(srv.store)
	sess.mu.Lock()
	srv.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	park.waitEntered(t)

	sess.mu.Lock()
	for i := 0; i < writeQueueDepth; i++ {
		srv.store.enqueuePersistLocked(sess)
	}
	srv.store.enqueuePersistLocked(sess)
	seq := sess.Seq
	sess.mu.Unlock()

	close(park.release)
	if !srv.store.drainWrites(sess) {
		t.Fatal("the released writer did not drain")
	}
	got := logs.writeQueueLines()
	if len(got) != 1 {
		t.Fatalf("a dropped queued write logged %d lines, want exactly 1: %q", len(got), got)
	}
	if !strings.Contains(got[0], "write queue: "+sess.ID+
		" seq "+itoa(seq)+":") {
		t.Fatalf("the drop line lost its session or sequence: %q", got[0])
	}
	if !strings.Contains(got[0], "full, queued write dropped") {
		t.Fatalf("the drop line lost its reason: %q", got[0])
	}
}

// TestDrainTimeoutIsLogged pins the third write-path diagnostic: a writer wedged in the
// filesystem is abandoned at drainTimeout, and the drain logs "write queue: <id> did not
// drain in <bound>; leaving its files alone". drainTimeout is a store field, so the test
// sets it to 50 ms; the park is released afterwards so the abandoned writer still exits.
func TestDrainTimeoutIsLogged(t *testing.T) {
	logs := &lockedLogBuffer{}
	srv := newTestServerWithOptions(t, Options{DataDir: t.TempDir(), Logger: log.New(logs, "", 0)})
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "DRAIN-LOG")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	if !srv.store.drainWrites(sess) {
		t.Fatal("the create write did not drain")
	}
	park := parkNextWrite(srv.store)
	sess.mu.Lock()
	srv.store.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	park.waitEntered(t)

	srv.store.drainTimeout = 50 * time.Millisecond
	if srv.store.drainWrites(sess) {
		t.Fatal("drain finished while the writer was parked")
	}
	srv.store.drainTimeout = time.Second
	close(park.release)
	if !srv.store.drainWrites(sess) {
		t.Fatal("the released writer did not drain")
	}

	got := logs.writeQueueLines()
	if len(got) != 1 {
		t.Fatalf("a timed-out drain logged %d lines, want exactly 1: %q", len(got), got)
	}
	if !strings.Contains(got[0], "write queue: "+sess.ID) || !strings.Contains(got[0], "did not drain in") {
		t.Fatalf("the drain line lost its session or bound: %q", got[0])
	}
	if !strings.Contains(got[0], "leaving its files alone") {
		t.Fatalf("the drain line lost its verdict: %q", got[0])
	}
}

// TestStatsGivingUpIsLogged pins the fourth write-path diagnostic: a finished run whose
// account write keeps failing is retried three times, then logged as "stats: giving up on
// run <id> after 3 attempts; that game is not recorded". The failure is a real one —
// RecordStats for an account that does not exist — and the seed plus the three flushes
// exercise the queueStatRecords line on the way there.
func TestStatsGivingUpIsLogged(t *testing.T) {
	logs := &lockedLogBuffer{}
	srv := newTestServerWithOptions(t, Options{DataDir: t.TempDir(), Logger: log.New(logs, "", 0)})
	auth, err := NewAuth(AuthConfig{Fake: true, Insecure: true}, t.TempDir(), log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("auth: %v", err)
	}
	srv.store.auth = auth

	const runID = 424242
	records := []statRecord{{sub: "no-such-acct", row: "solo", win: true, medal: 0, runID: runID}}
	srv.store.queueStatRecords(nil, records, errors.New("test: seed failure"))
	srv.store.flushPendingStats()
	srv.store.flushPendingStats()
	srv.store.flushPendingStats()

	queued := len(srv.store.pendingStats)
	if queued != 0 {
		t.Fatalf("%d runs still queued after three failed flushes", queued)
	}
	var seedLine, giveUpLine string
	for _, line := range logs.lines() {
		if strings.Contains(line, "could not be written") && strings.Contains(line, itoa(runID)) {
			seedLine = line
		}
		if strings.Contains(line, "giving up on run "+itoa(runID)) {
			giveUpLine = line
		}
	}
	if seedLine == "" {
		t.Fatalf("the queued retry left no \"could not be written\" line: %q", logs.lines())
	}
	if giveUpLine == "" {
		t.Fatalf("three failed flushes left no \"giving up\" line: %q", logs.lines())
	}
	if !strings.Contains(giveUpLine, "after 3 attempts") || !strings.Contains(giveUpLine, "that game is not recorded") {
		t.Fatalf("the give-up line lost its count or verdict: %q", giveUpLine)
	}
}

// TestARetryWhileTheSaveIsStillInFlightSaysBusy is the in-flight half of Group 0 #7: a
// retry that arrives while the first attempt's snapshot is still in the writer must be
// told the save may still land (log_busy, 503), because retrying the same id is then the
// right move. The writeFailHook holds the snapshot job inside the writer, so the retry
// lands in the window between the enqueue and the wait's answer; the hook then fails both
// attempts, proving the busy answer was made while a doomed save was still in flight.
// Busy is a state of the wait, not a prediction about the disk: the same answer is honest
// whether the save lands or not.
func TestARetryWhileTheSaveIsStillInFlightSaysBusy(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("deal the table: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	if !host.store.drainWrites(sess) {
		t.Fatal("the deal writes did not drain")
	}

	// The gate holds the snapshot job inside the writer. Entering it proves the first
	// attempt has already applied and enqueued (the writer only sees the job after the
	// session lock is released), so the cache entry the retry must hit exists.
	entered := make(chan struct{}, 1)
	gate := make(chan struct{})
	host.store.writeFailHook = func(_ *Session, job writeJob) error {
		if job.kind != writeSessionFile {
			return nil
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		<-gate
		return errors.New("test: the save fails after the retry")
	}

	actor := host
	view := host.get("/api/rooms/" + host.code)
	legal, _ := view["state"].(map[string]any)["legal"].([]any)
	if len(legal) == 0 {
		actor = &guest
		view = guest.get("/api/rooms/" + guest.code)
		legal, _ = view["state"].(map[string]any)["legal"].([]any)
	}
	if len(legal) == 0 {
		t.Fatal("neither seat has a legal action")
	}
	action := wireActionFromView(legal[0].(map[string]any))
	seq := int(view["seq"].(float64))
	post := func() (*http.Response, map[string]any) {
		return actor.do(http.MethodPost, "/api/rooms/"+host.code+"/actions", map[string]any{
			"actionId": "in-flight-retry", "expectedSeq": seq, "action": action,
		}, true)
	}

	answered := make(chan actionAnswer, 1)
	go func() {
		resp, out := post()
		answered <- actionAnswer{resp, out}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first attempt's snapshot never reached the writer")
	}

	// The save is still in flight: the same id is answered log_busy, 503, never a board.
	resp, out := post()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("the in-flight retry answered %d %v, want 503", resp.StatusCode, out)
	}
	if out["error"] != "log_busy" {
		t.Fatalf("the in-flight retry's code = %v, want log_busy", out["error"])
	}
	if _, ok := out["state"]; ok {
		t.Fatalf("the in-flight retry carried a board: %v", out)
	}

	// Both attempts now fail, so the first attempt's own answer is the redacted write
	// failure. The busy above was answered while this save was in flight (and doomed).
	close(gate)
	got := <-answered
	if got.resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("the first attempt answered %d %v, want 500", got.resp.StatusCode, got.out)
	}
	if got.out["error"] != "log_unavailable" {
		t.Fatalf("the first attempt's code = %v, want log_unavailable", got.out["error"])
	}
	host.store.writeFailHook = nil
	host.store.drainWrites(sess)
}

// TestARetryOfAnIdWhoseSaveFailedSaysLost is the futile half of Group 0 #7: once the
// first attempt's own wait has failed, the same id can never confirm, so a retry of it
// must be told to re-read the board (log_lost, 503) instead of being invited to retry
// forever. Both writer attempts at the snapshot fail — runJob's single retry included —
// so the first attempt's failure is definitive before the retry is sent.
func TestARetryOfAnIdWhoseSaveFailedSaysLost(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("deal the table: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	if !host.store.drainWrites(sess) {
		t.Fatal("the deal writes did not drain")
	}

	// Fail both attempts at the first snapshot job the hook sees — runJob retries once,
	// so a hook that fails only the first attempt lets the retry land and no loss is
	// recorded, which is exactly how TestSoloSessionViewReportsStateBehind first failed.
	var hooked sync.Mutex
	failNo := int64(-1)
	host.store.writeFailHook = func(_ *Session, job writeJob) error {
		if job.kind != writeSessionFile {
			return nil
		}
		hooked.Lock()
		defer hooked.Unlock()
		if failNo < 0 {
			failNo = job.snapNo
		}
		if job.snapNo == failNo {
			return errors.New("test: forced loss")
		}
		return nil
	}

	actor := host
	view := host.get("/api/rooms/" + host.code)
	legal, _ := view["state"].(map[string]any)["legal"].([]any)
	if len(legal) == 0 {
		actor = &guest
		view = guest.get("/api/rooms/" + guest.code)
		legal, _ = view["state"].(map[string]any)["legal"].([]any)
	}
	if len(legal) == 0 {
		t.Fatal("neither seat has a legal action")
	}
	action := wireActionFromView(legal[0].(map[string]any))
	seq := int(view["seq"].(float64))
	post := func() (*http.Response, map[string]any) {
		return actor.do(http.MethodPost, "/api/rooms/"+host.code+"/actions", map[string]any{
			"actionId": "lost-save-retry", "expectedSeq": seq, "action": action,
		}, true)
	}

	// The first attempt applies the move in memory, then its save fails definitively.
	resp, out := post()
	if resp.StatusCode < 500 {
		t.Fatalf("the first attempt answered %d %v, want the redacted 5xx", resp.StatusCode, out)
	}
	if out["error"] != "log_unavailable" {
		t.Fatalf("the first attempt's code = %v, want log_unavailable", out["error"])
	}
	if _, ok := out["state"]; ok {
		t.Fatalf("the failed first attempt carried a board: %v", out)
	}

	// The retry of that same id is futile: it must be answered log_lost, 503 — a
	// different code from the in-flight answer, or the two cases are still collapsed.
	host.store.writeFailHook = nil
	if !host.store.drainWrites(sess) {
		t.Fatal("the failing write did not drain")
	}
	resp, out = post()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("the retry of a lost save answered %d %v, want 503", resp.StatusCode, out)
	}
	if out["error"] != "log_lost" {
		t.Fatalf("the retry of a lost save was answered %v, want log_lost", out["error"])
	}
	if _, ok := out["state"]; ok {
		t.Fatalf("the futile retry carried a board: %v", out)
	}
	if got := host.store.Sequence(sess); got != seq+1 {
		t.Fatalf("the futile retry applied the move a second time: seq %d, want %d", got, seq+1)
	}
}

func itoa(n int) string {
	return fmt.Sprintf("%d", n)
}
