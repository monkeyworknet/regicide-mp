package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"regicide/engine"
	"regicide/replay"
)

// Recording: every applied action is appended to <data>/replays/<id>.jsonl, together
// with the state hash it produced. The file is written under the session lock, in the
// same order the actions were applied, so it is the game's own account of itself.
//
// A replay is the only artefact that contains hidden information (the hands), so it
// is never served to a spectator and it is deleted with its session.

func (s *Store) replayPath(id string) string {
	return filepath.Join(s.dir, "replays", id+".jsonl")
}

// openReplay opens the file for appending, creating it if this is the first write.
func (s *Store) openReplay(sess *Session) (*os.File, error) {
	if err := os.MkdirAll(filepath.Join(s.dir, "replays"), 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(s.replayPath(sess.ID), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
}

// replayHeader describes the deal that has just been made.
func (s *Store) replayHeader(sess *Session) replay.Header {
	mode, room := "solo", ""
	players := []replay.Player{{Seat: 0, Name: "player"}}
	if sess.Room != nil {
		mode, room = "coop", sess.Room.Code
		players = players[:0]
		for _, seat := range sess.Room.Seats {
			players = append(players, replay.Player{Seat: seat.Seat, Name: seat.Name})
		}
	}
	return replay.Header{
		Mode:       mode,
		Room:       room,
		Seed:       sess.Game.Seed,
		SeedRandom: sess.Game.SeedRandom,
		Theme:      sess.Game.Theme,
		Jokers:     append([]string(nil), sess.Game.Jokers...),
		Rules:      sess.Game.Rules,
		NumPlayers: len(sess.Game.Players),
		Players:    players,
		// The authored board travels with the file: a lesson replay that omitted it could not rebuild the
		// game it records (F8).
		Opening:   sess.Opening,
		StartedAt: s.now(),
	}
}

// startReplayLocked queues the log's reset: rotate a finished game's file first when
// asked, then truncate and write the header. The caller holds the lock; the file I/O
// runs on the session's writer, in queue order with the steps that follow it.
func (s *Store) startReplayLocked(sess *Session, rotate bool) {
	if s.writeSuppressedLocked(sess) {
		return
	}
	header := s.replayHeader(sess)
	s.enqueueLocked(sess, writeJob{kind: writeReplayStart, seq: sess.Seq, header: &header, rotate: rotate})
}

// rotateReplayFile gives a finished game's log its numbered name. Writer only: the
// games counter it bumps has no other reader or writer.
func (s *Store) rotateReplayFile(sess *Session) {
	current := s.replayPath(sess.ID)
	if _, err := os.Stat(current); err != nil {
		return
	}
	sess.mu.Lock()
	sess.games++
	game := sess.games
	sess.mu.Unlock()
	_ = os.Rename(current, filepath.Join(s.dir, "replays", fmt.Sprintf("%s.game%d.jsonl", sess.ID, game)))
}

// lostReason is the readable loss reason, empty on a win.
func lostReason(g engine.Game) string {
	if g.Phase == engine.Lost {
		return g.LostReason.String()
	}
	return ""
}

// replayFile returns the recorded log for a session, or false when none was written.
func (s *Store) replayFile(id string) ([]byte, bool) {
	raw, err := os.ReadFile(s.replayPath(id))
	if err != nil || len(raw) == 0 {
		return nil, false
	}
	return raw, true
}

// deleteReplay removes a session's log with the session itself.
func (s *Store) deleteReplay(id string) {
	_ = os.Remove(s.replayPath(id))
}

// ---- per-session write queue ----------------------------------------------
//
// Disk writes used to happen inside the session lock: a slow filesystem blocked
// every seat and every spectator poll for as long as the write took (F-29), a
// failed replay write was swallowed after the action had already been committed
// (F-8), and the two write paths disagreed about which seat acted (F-9).
//
// ONE RULE, and it is the whole contract of this file (D-99):
//
//   Every session write goes through this queue, and every caller enqueues while it
//   holds sess.mu, so the queue order is the order the session changed. No file I/O
//   happens under the lock: marshalling is fine, the Write and the Sync are not.
//   A write is CONFIRMED when the handler's answer hands the client a credential (a
//   seat token, a rejoin key) or a board it will act on at once; that caller enqueues
//   and then waits for its own job AFTER releasing the lock. Everything else is
//   QUEUED: the answer does not depend on the disk.
//
// One writer over one FIFO queue is the whole ordering guarantee. There is
// deliberately no lastWrittenSeq skip: replay steps share their action's seq and
// TouchSeat/SetSeatAccount never bump it, so a seq filter would drop writes that must
// land -- every replay step after the first of an action, and every touch.
//
// The writer re-checks sess.deleted under sess.mu, and the store's tombstone, before
// it touches the disk. That is what stops a job queued before a delete from recreating
// the files the delete removed.

// writeQueueDepth bounds one session's backlog. A full queue means the disk is
// slower than the table, which is a bug to surface, not a policy to enforce.
const writeQueueDepth = 256

// writeEnqueueTimeout is how long a CONFIRMED action waits for room in the queue before
// it is refused. A queued write never waits: when the queue is full it is dropped at once
// and the session is marked degraded. Holding sess.mu for two seconds would stall every
// poll, stream frame and view, which is the latency D-99 removes.
const writeEnqueueTimeout = 2 * time.Second

// maxTombstones bounds the deleted-id set. A tombstone is needed while a request that
// already holds the Session pointer can still enqueue a write: Delete and GC mark the id
// BEFORE draining its writer. A drain may time out (Store.drainTimeout) — Delete then
// returns while the writer can still be in flight and deliberately leaves its files to
// the next sweep, so a job enqueued on the retained pointer after that return must still
// be suppressed. The ring keeps the 4096 most recently deleted ids: the bound assumes no
// abandoned writer survives 4096 later deletions before its files are reclaimed. That
// is the residual risk of a bounded tombstone set.
const maxTombstones = 4096

// errSessionDeleted is a job dropped because the session is gone. It is not a failure:
// there is nothing to write and nothing to report as degraded.
var errSessionDeleted = errors.New("session deleted")

// errWriteQueueFull is returned to a confirmed writer whose job could not be queued at
// all: the disk has fallen far enough behind that the answer cannot be promised.
var errWriteQueueFull = errors.New("write queue full")

// errWriteWaitTimeout is returned to a confirmed caller whose job did not land before
// the store's drain deadline. The answer cannot promise durability at that point, so
// the handler must report the failure instead of handing out a credential or a board.
var errWriteWaitTimeout = errors.New("confirmed write did not reach the disk in time")

// errWriteFailed is returned to a confirmed caller when the disk write itself failed after
// retry. The underlying error (which may carry a filesystem path) is logged server-side
// and never sent to the client.
var errWriteFailed = errors.New("write failed")

type writeKind uint8

const (
	writeSessionFile writeKind = iota
	writeReplayStep
	writeReplayStart
)

// writeJob is one unit of work. Everything it needs was captured under the lock, so
// the writer never reads mutable session state.
type writeJob struct {
	kind   writeKind
	seq    int
	snap   []byte         // writeSessionFile
	step   *replay.Step   // writeReplayStep
	result *replay.Result // writeReplayStep, when the game just ended
	header *replay.Header // writeReplayStart
	rotate bool           // writeReplayStart: give a finished game's log its numbered name
	// gap and snapNo are the two ordering captures, one legacy and one live. gap is
	// sess.snapshotDrops at enqueue and only tests read it now. snapNo is the enqueue sequence,
	// and it is what stateBehindLocked orders by: a landed snapshot advances snapLanded and a
	// lost one raises snapLost, both to this number. See the snapNext field comment in
	// store.go for the invariant.
	gap    int64
	snapNo int64 // writeSessionFile: enqueue sequence; drives stateBehindLocked
	// done receives the job's result when the caller must not answer before the write
	// landed. Nil for a queued write. Buffered, so the writer never waits on a waiter.
	done chan error
}

// startWriterLocked creates the session's queue and goroutine. Caller holds sess.mu.
func (s *Store) startWriterLocked(sess *Session) {
	if sess.outq != nil {
		return
	}
	outq := make(chan writeJob, writeQueueDepth)
	done := make(chan struct{})
	sess.outq = outq
	sess.writerDone = done
	// The channels are passed in, not read from the session: drainWrites clears the
	// fields, and ranging over a field that became nil would wedge this goroutine on
	// a nil channel forever (found by TestF9SoloStepRecordsTheActor).
	go s.runWriter(sess, outq, done)
}

// runWriter drains one session's queue, in order, for the life of the session.
func (s *Store) runWriter(sess *Session, outq <-chan writeJob, done chan<- struct{}) {
	defer close(done)
	for job := range outq {
		err := s.runJob(sess, job)
		if err == nil && job.kind == writeSessionFile {
			// The saved file now holds this snapshot. If no drop came after it, the
			// file is in step with the session again and the player's notice goes:
			// this is the write that clears stateBehindLocked, recorded before the
			// confirmed waiter is released so its own answer already says so.
			sess.mu.Lock()
			sess.snapshotLanded = job.gap
			if job.snapNo > sess.snapLanded {
				sess.snapLanded = job.snapNo
			}
			sess.mu.Unlock()
		}
		if s.beforeDoneHook != nil {
			s.beforeDoneHook(sess, job)
		}
		if job.done != nil {
			job.done <- err
		}
	}
}

// runJob performs one job, retrying a failure once. A job for a deleted session is
// dropped, not retried and not counted as a degradation.
func (s *Store) runJob(sess *Session, job writeJob) error {
	err := s.attemptWrite(sess, job)
	if err == nil || errors.Is(err, errSessionDeleted) {
		return err
	}
	// One retry: a transient failure (a full disk for a moment) should not cost the
	// log. A second failure marks the session degraded, which the room view reports,
	// so the host knows the download will be short.
	err = s.attemptWrite(sess, job)
	if err == nil || errors.Is(err, errSessionDeleted) {
		return err
	}
	if s.logf != nil {
		s.logf("write queue: %s seq %d: %v", sess.ID, job.seq, err)
	}
	sess.mu.Lock()
	sess.degraded = true
	if job.kind == writeSessionFile {
		// The snapshot did not reach the disk after a retry: the saved state is
		// behind until a later snapshot lands.
		sess.snapshotDrops++
		if job.snapNo > sess.snapLost {
			sess.snapLost = job.snapNo
		}
	}
	sess.mu.Unlock()
	return fmt.Errorf("%w: %w", errWriteFailed, err)
}

// attemptWrite is one try at a job: mark the session busy, take the test hook, re-check
// that the session still exists, then touch the disk.
//
// The busy flag covers the whole job, not just the queue: the writer dequeues before it
// touches the disk, so GC could see an empty queue and delete the files of a write that
// was still in flight. The re-check is the delete-resurrection guard: a job queued
// before the delete may reach the writer after the files are gone.
func (s *Store) attemptWrite(sess *Session, job writeJob) error {
	sess.mu.Lock()
	sess.writing = true
	deleted := s.writeSuppressedLocked(sess)
	sess.mu.Unlock()
	if !deleted && s.writeHook != nil {
		s.writeHook(sess, job)
	}
	err := errSessionDeleted
	if !deleted {
		err = nil
		if s.writeFailHook != nil {
			err = s.writeFailHook(sess, job)
		}
		if err == nil {
			err = s.runWrite(sess, job)
		}
	}
	sess.mu.Lock()
	sess.writing = false
	sess.mu.Unlock()
	return err
}

// runWrite performs one job. It never touches the session lock: everything it needs
// travels in the job, and sess.ID is immutable.
func (s *Store) runWrite(sess *Session, job writeJob) error {
	switch job.kind {
	case writeSessionFile:
		return s.writeFile(s.sessionPath(sess.ID), job.snap)
	case writeReplayStart:
		if job.rotate {
			s.rotateReplayFile(sess)
		}
		f, err := s.openReplay(sess)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := f.Truncate(0); err != nil {
			return err
		}
		if job.header == nil {
			return nil
		}
		return replay.NewWriter(f).WriteHeader(*job.header)
	case writeReplayStep:
		f, err := s.openReplay(sess)
		if err != nil {
			return err
		}
		defer f.Close()
		w := replay.NewWriter(f)
		if job.step != nil {
			if err := w.WriteStep(*job.step); err != nil {
				return err
			}
		}
		if job.result != nil {
			return w.WriteResult(*job.result)
		}
		return nil
	}
	return nil
}

// enqueueLocked hands one job to the session's writer. Caller holds sess.mu, which
// is what makes the order of two actions the order of their writes. A QUEUED job is
// dropped when the queue is full — the answer does not depend on it, and the degraded
// flag reports the loss without holding the lock for a slow disk (a dropped snapshot
// also marks the saved state behind for the seat; see stateBehindLocked). A CONFIRMED
// job may wait for room, because it cannot be answered honestly unless it is queued.
func (s *Store) enqueueLocked(sess *Session, job writeJob) bool {
	s.startWriterLocked(sess)
	// Captured before the job can be dropped, so the writer can tell a snapshot that
	// landed after a later drop (an older state) from one that caught the file up.
	job.gap = sess.snapshotDrops
	if job.kind == writeSessionFile {
		sess.snapNext++
		job.snapNo = sess.snapNext
	}
	// The common case is a queue with room; a timer there is one allocation and one
	// live timer per action for nothing.
	select {
	case sess.outq <- job:
		return true
	default:
	}
	if job.done == nil {
		sess.degraded = true
		if job.kind == writeSessionFile {
			// The saved state did not get this snapshot. A seat is told through
			// stateBehindLocked; the next snapshot that does land clears it.
			sess.snapshotDrops++
			if job.snapNo > sess.snapLost {
				sess.snapLost = job.snapNo
			}
		}
		if s.logf != nil {
			s.logf("write queue: %s seq %d: full, queued write dropped", sess.ID, job.seq)
		}
		return false
	}
	timer := time.NewTimer(writeEnqueueTimeout)
	defer timer.Stop()
	select {
	case sess.outq <- job:
		return true
	case <-timer.C:
		// The disk has stopped keeping up. The action is already committed in
		// memory, so the honest move is to say the log is degraded, not to block
		// the table forever or to pretend the write happened.
		sess.degraded = true
		if job.kind == writeSessionFile {
			// The confirmed caller is told with a 503, but its snapshot is still in
			// no file, and no later answer may claim the saved state is current until
			// a snapshot lands.
			sess.snapshotDrops++
			if job.snapNo > sess.snapLost {
				sess.snapLost = job.snapNo
			}
		}
		if job.done != nil {
			// A confirmed caller is waiting on this channel; it must learn that the
			// write was never queued instead of waiting for a job nobody will run.
			job.done <- errWriteQueueFull
		}
		return false
	}
}

// writeWait is one confirmed write's completion. Wait for it with the session lock
// released: the point of the queue is that no caller holds the lock across a disk write
// or across the wait for one.
//
// The bound is the store's drain deadline, captured when the job was enqueued — not a fresh
// clock started at wait(). A duration started here stacked on top of a slow enqueue: a full
// queue spends up to writeEnqueueTimeout before the job is in at all, so the worst case was
// writeEnqueueTimeout + drainTimeout (~12 s), past the 10 s Shutdown budget main.go gives
// itself, which then exits 1 on a clean shutdown (R2-3). A deadline already past clamps to
// zero and answers at once.
type writeWait struct {
	done     chan error
	deadline time.Time // zero when the answer is already decided
	// logf and sessionID ride here because the caller's copy of a timeout is redacted to
	// log_unavailable: the log keeps the session and the deadline, the client does not.
	logf      func(format string, args ...any)
	sessionID string
}

func (w *writeWait) wait() error {
	if w == nil {
		return nil
	}
	if w.deadline.IsZero() {
		return <-w.done
	}
	remaining := time.Until(w.deadline)
	if remaining < 0 {
		remaining = 0
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case err := <-w.done:
		return err
	case <-timer.C:
		// The timer and a landed result can be ready at the same instant: the writer
		// put its answer in the buffered done channel, and the deadline expired in
		// the same moment. Go picks a ready case at random, so the timer may win
		// even though the write is already on the disk. A landed write reports its
		// own result: only a write that has NOT landed is a timeout. One
		// non-blocking check, and the deadline keeps its meaning either way.
		select {
		case err := <-w.done:
			return err
		default:
		}
		if w.logf != nil {
			w.logf("write queue: %s: confirmed write did not land before deadline %s; the client is told to retry",
				w.sessionID, w.deadline.UTC().Format(time.RFC3339Nano))
		}
		return fmt.Errorf("%w (deadline %s)", errWriteWaitTimeout, w.deadline.UTC().Format(time.RFC3339Nano))
	}
}

// failedWrite is a writeWait that is already decided, for a job that was never queued.
func failedWrite(err error) *writeWait {
	done := make(chan error, 1)
	done <- err
	return &writeWait{done: done}
}

// persistConfirmedLocked queues a snapshot whose caller may not answer before it is on
// disk: the response hands out a seat credential or a board the client acts on at once.
// The caller releases sess.mu and then calls wait on the result.
func (s *Store) persistConfirmedLocked(sess *Session) *writeWait {
	if s.writeSuppressedLocked(sess) {
		return failedWrite(errSessionDeleted)
	}
	payload, err := json.Marshal(sess)
	if err != nil {
		sess.degraded = true
		// The snapshot was never queued, so the saved state stays behind.
		sess.snapshotDrops++
		sess.snapNext++
		if sess.snapNext > sess.snapLost {
			sess.snapLost = sess.snapNext
		}
		return failedWrite(fmt.Errorf("%w: %w", errWriteFailed, err))
	}
	job := writeJob{kind: writeSessionFile, seq: sess.Seq, snap: payload, done: make(chan error, 1)}
	// The deadline runs from here, before a full queue can spend part of it: the caller's
	// bound is one drain, not a drain plus the enqueue wait (R2-3).
	deadline := time.Now().Add(s.drainTimeout)
	s.enqueueLocked(sess, job)
	return &writeWait{done: job.done, deadline: deadline, logf: s.logf, sessionID: sess.ID}
}

// enqueuePersistLocked queues a session snapshot.
func (s *Store) enqueuePersistLocked(sess *Session) {
	if s.writeSuppressedLocked(sess) {
		return
	}
	payload, err := json.Marshal(sess)
	if err != nil {
		sess.degraded = true
		// The snapshot was never queued, so the saved state stays behind.
		sess.snapshotDrops++
		sess.snapNext++
		if sess.snapNext > sess.snapLost {
			sess.snapLost = sess.snapNext
		}
		return
	}
	s.enqueueLocked(sess, writeJob{kind: writeSessionFile, seq: sess.Seq, snap: payload})
}

// writeSuppressedLocked says whether a write for this session must be dropped: it has
// been deleted, or its id is tombstoned. Caller holds sess.mu; tombMu is a leaf lock
// below the session lock and never takes anything else.
func (s *Store) writeSuppressedLocked(sess *Session) bool {
	if sess.deleted {
		return true
	}
	return s.tombstoned(sess.ID)
}

// tombstone remembers that an id was deleted, so a writer that starts after the files
// are gone drops its job instead of recreating them. The ring keeps the last
// maxTombstones ids; see the constant for why eviction is safe.
func (s *Store) tombstone(id string) {
	s.tombMu.Lock()
	defer s.tombMu.Unlock()
	if _, ok := s.tombstones[id]; ok {
		return
	}
	s.tombstones[id] = struct{}{}
	if len(s.tombRing) < maxTombstones {
		s.tombRing = append(s.tombRing, id)
		return
	}
	delete(s.tombstones, s.tombRing[s.tombNext])
	s.tombRing[s.tombNext] = id
	s.tombNext = (s.tombNext + 1) % maxTombstones
}

// tombstoned reports whether an id has been deleted.
func (s *Store) tombstoned(id string) bool {
	s.tombMu.Lock()
	_, ok := s.tombstones[id]
	s.tombMu.Unlock()
	return ok
}

// enqueueStepLocked queues one replay step (and the result line, if the game just
// ended). The caller holds the lock and has already applied the action.
func (s *Store) enqueueStepLocked(sess *Session, seat int, act engine.Action, g engine.Game) {
	if s.writeSuppressedLocked(sess) {
		return
	}
	raw, err := engine.MarshalAction(act)
	if err != nil {
		// A step that cannot be marshalled would leave a gap in the log while the
		// action is committed in memory: say so on the room view.
		sess.degraded = true
		return
	}
	step := &replay.Step{
		Seq: sess.Seq, Seat: seat, Action: raw, Hash: engine.StateHash(g),
		Turn: g.TurnNo, Phase: g.Phase.String(), Hands: engine.HandSizes(g),
	}
	job := writeJob{kind: writeReplayStep, seq: sess.Seq, step: step}
	if g.Phase == engine.Won || g.Phase == engine.Lost {
		job.result = &replay.Result{
			Phase: g.Phase.String(), Won: g.Phase == engine.Won,
			LostReason: lostReason(g), LostSeat: g.LostSeat,
			TurnNo: g.TurnNo, CastleLeft: len(g.Castle), JestersUsed: g.JestersUsed,
		}
	}
	s.enqueueLocked(sess, job)
}

// drainWrites waits for a session's queue to empty and stops its writer. A closed
// queue cannot be reused, so this is only for shutdown and deletion.
// drainWrites closes the queue and waits for the writer. It reports whether the writer
// finished: a timeout means a file may still be written, and a caller that is about to
// delete that file has to know (F-37). The wait is bounded by Store.drainTimeout so a
// wedged writer cannot hold a delete forever; when it expires the files are left to the
// next sweep rather than removed out from under the writer.
func (s *Store) drainWrites(sess *Session) bool {
	sess.mu.Lock()
	outq, done := sess.outq, sess.writerDone
	sess.outq = nil
	sess.writerDone = nil
	sess.mu.Unlock()
	if outq == nil {
		return true
	}
	close(outq)
	if s.drainWaitHook != nil {
		s.drainWaitHook(sess)
	}
	select {
	case <-done:
		return true
	case <-time.After(s.drainTimeout):
		if s.logf != nil {
			s.logf("write queue: %s did not drain in %s; leaving its files alone", sess.ID, s.drainTimeout)
		}
		return false
	}
}

// FlushWrites drains every session's queue. The server calls it on shutdown so no
// acknowledged action is lost.
func (s *Store) FlushWrites() {
	for _, sess := range s.sessionList() {
		// Drain any backlog first: a full queue (writeQueueDepth deep) would discard a
		// queued recovery snapshot, and blocking under sess.mu to wait for room would
		// deadlock attemptWrite when it takes sess.mu to clear sess.writing. Once drained,
		// enqueue one fresh snapshot on an empty queue and drain it so the newest state
		// reaches the disk (R2-4). The recovery enqueue is CONFIRMED, not queued: a producer
		// that enqueues at least 256 jobs between the drain returning and the enqueue taking
		// sess.mu would silently drop a queued snapshot at the one moment the repair path
		// exists for, so a full queue is reported through the shutdown log line instead of
		// dropped silently.
		//
		// When the first drain times out the recovery snapshot is deliberately not
		// attempted: enqueueing would start a second writer beside the wedged one, which is
		// the hazard the drain-first order exists to avoid. Shutdown is now up to two bounded
		// drains per session (~20 s at defaultDrainTimeout), outside main.go's 10 s Shutdown
		// context; FlushWrites does not set shutdownErr, so it cannot flip os.Exit(1) — that
		// is what makes the doubled bound acceptable.
		if s.drainWrites(sess) {
			sess.mu.Lock()
			wait := s.persistConfirmedLocked(sess)
			sess.mu.Unlock()
			if err := wait.wait(); err != nil && s.logf != nil {
				s.logf("shutdown: %s: the recovery snapshot did not land: %v", sess.ID, err)
			}
			s.drainWrites(sess)
		}
	}
	// A finished run whose account write failed is still owed to the player: shutdown is the last chance to
	// record it (C7).
	s.flushPendingStats()
}

// ReplayDegraded reports whether a session's log fell behind. The room view carries
// it so the host is not told a short replay is the whole game.
func (s *Store) ReplayDegraded(sess *Session) bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.degraded
}

// StateBehind reports whether the session's saved file is older than the session. The room
// answers take it from a Projection; the solo answers need the same value without building
// one, so a solo player is told when a snapshot was lost.
func (s *Store) StateBehind(sess *Session) bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.stateBehindLocked()
}

// stateBehindLocked says whether the session's saved file is older than the session:
// true when a snapshot was lost and no snapshot with a higher sequence has landed
// since; a snapshot that is merely queued is not behind. It is the player-facing half
// of the drop policy (T2.4), reported only to a seat. Caller holds sess.mu.
func (sess *Session) stateBehindLocked() bool {
	return sess.snapLanded < sess.snapLost
}

// deleteReplays removes every log a session wrote: the current file and the numbered
// ones kept by play-again.
func (s *Store) deleteReplays(id string) {
	s.deleteReplay(id)
	matches, err := filepath.Glob(filepath.Join(s.dir, "replays", id+".game*.jsonl"))
	if err != nil {
		return
	}
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

// replayTicketTTL is how long a viewer ticket lives. Short enough that a URL pasted
// into a chat is worthless by the time anyone reads it.
const replayTicketTTL = 2 * time.Minute

// ReplayTicket mints one viewer ticket for this session.
func (s *Store) ReplayTicket(sess *Session) (string, int) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.replayTickets == nil {
		sess.replayTickets = map[string]time.Time{}
	}
	now := s.now()
	for id, expires := range sess.replayTickets {
		if now.After(expires) {
			delete(sess.replayTickets, id)
		}
	}
	ticket := newID()
	sess.replayTickets[ticket] = now.Add(replayTicketTTL)
	return ticket, int(replayTicketTTL.Seconds())
}

// SessionByReplayTicket resolves a viewer ticket, or returns nothing when it has
// expired or was never issued.
func (s *Store) SessionByReplayTicket(ticket string) (*Session, bool) {
	if ticket == "" {
		return nil, false
	}
	now := s.now()
	for _, sess := range s.sessionList() {
		sess.mu.Lock()
		expires, ok := sess.replayTickets[ticket]
		if ok && now.After(expires) {
			delete(sess.replayTickets, ticket)
			ok = false
		}
		sess.mu.Unlock()
		if ok {
			return sess, true
		}
	}
	return nil, false
}

// flushWrites waits for a session's queue to empty without closing it. A reader that
// has to see every acknowledged action (the replay viewer, the host's download) calls
// this first: writes are queued, so the file is a few milliseconds behind the table.
// flushWrites waits for a session's queue to empty, and says whether it did. The old
// version spun for one second and then returned success implicitly, so the replay view
// could serve a log that was still being written (F-37).
func (s *Store) flushWrites(sess *Session) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		empty := sess.outq == nil || len(sess.outq) == 0
		busy := sess.writing
		sess.mu.Unlock()
		if empty && !busy {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}
