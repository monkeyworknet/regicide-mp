package server

import (
	"errors"
	"time"

	"regicide/bot"
	"regicide/engine"
)

// AddBotSeat puts a bot in the next empty lobby chair. Bots are seats like any
// other: they count toward the 2-4 player table and are replaceable mid-game.
func (s *Store) AddBotSeat(sess *Session, hostSeat int) (seatNo int, err error) {
	// The response names the new chair on the lobby the host acts on: a restart
	// before the snapshot lands would lose it, so this write is confirmed.
	var wait *writeWait
	sess.mu.Lock()
	defer func() {
		sess.mu.Unlock()
		if wait != nil && err == nil {
			err = wait.wait()
		}
	}()
	if sess.Room == nil {
		return 0, ErrNoRoom
	}
	if sess.Room.Cancelled {
		return 0, ErrCancelled
	}
	if hostSeat != sess.Room.HostSeat {
		return 0, ErrNotHost
	}
	// A rematch lobby has a fixed seat book: a bot replaces a player, it never takes a new
	// chair in a room that has been dealt to (D-102).
	if !sess.Room.Lobby {
		return 0, ErrRoomStarted
	}
	if len(sess.Room.Seats) >= roomCapacity {
		return 0, ErrRoomFull
	}
	now := s.now()
	seatNo = len(sess.Room.Seats)
	sess.Room.Seats = append(sess.Room.Seats, RoomSeat{
		Seat: seatNo, Name: sess.nextName(), Ready: true, Bot: true,
		JoinedAt: now, LastSeen: now,
	})
	sess.Seq++
	sess.UpdatedAt = now
	wait = s.persistConfirmedLocked(sess)
	return seatNo, nil
}

// SetBotFill turns the 60-second disconnect recovery on or off. Host only, lobby only.
func (s *Store) SetBotFill(sess *Session, hostSeat int, on bool) error {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.Room == nil {
		return ErrNoRoom
	}
	if sess.Room.Cancelled {
		return ErrCancelled
	}
	if hostSeat != sess.Room.HostSeat {
		return ErrNotHost
	}
	// Bot fill keeps a live deal moving; a waiting room is not one, and the rule is already
	// frozen with the finished game (D-102).
	if !sess.Room.Lobby {
		return ErrRoomStarted
	}
	sess.Room.BotFill = on
	sess.Seq++
	sess.UpdatedAt = s.now()
	s.enqueuePersistLocked(sess)
	return nil
}

// SetBotSeat hands an away seat to the bot, or takes it back. Host only, and only for a
// seat the table has already lost: a bot replaces an absent player, it never takes a
// seat from someone who is there (T7.5).
func (s *Store) SetBotSeat(sess *Session, hostSeat, seat int, on bool) error {
	sess.mu.Lock()
	if sess.Room == nil {
		sess.mu.Unlock()
		return ErrNoRoom
	}
	if sess.Room.Cancelled {
		sess.mu.Unlock()
		return ErrCancelled
	}
	if hostSeat != sess.Room.HostSeat {
		sess.mu.Unlock()
		return ErrNotHost
	}
	// A rematch lobby is a dealt table here: the host may still hand a missing seat to a
	// bot, because that seat is the one the next deal will fill.
	if sess.Room.Lobby {
		sess.mu.Unlock()
		return ErrRoomStarted
	}
	if seat < 0 || seat >= len(sess.Room.Seats) {
		sess.mu.Unlock()
		return ErrNoRoom
	}
	if on {
		// A bot cannot hold the menu, so it must never hold the crown: the host handing
		// its own chair over would leave cancel/again/watching dead until that seat fell
		// silent for takeAfter, with nothing on screen to explain it.
		if seat == sess.Room.HostSeat {
			sess.mu.Unlock()
			return ErrNotReady
		}
		rs := &sess.Room.Seats[seat]
		if !rs.Bot && !rs.Left && s.now().Sub(rs.LastSeen) < awayAfter {
			sess.mu.Unlock()
			return ErrSeatPresent
		}
		rs.Bot = true
	} else {
		sess.Room.Seats[seat].Bot = false
	}
	start, stop, done := reconcileBotsLocked(sess)
	// Every other seat-book write bumps the sequence and persists; this one used to
	// only set UpdatedAt, so a bot toggle was invisible to the sequence guard on the
	// next frame and did not survive a restart.
	sess.Seq++
	sess.UpdatedAt = s.now()
	s.enqueuePersistLocked(sess)
	sess.mu.Unlock()

	if start {
		// Same guarded launch as every other site: a seat-book write unlocks before launching, and a
		// launch that raced a stop must not start a loop for an arm that is no longer current.
		goStartBot(s, sess, start, stop, done)
	}
	return nil
}

// reconcileBotsLocked makes the one bot goroutine match the seat book. The caller
// holds sess.mu. It returns start=true exactly once per bot run, with the stop
// channel that run must watch.
func reconcileBotsLocked(sess *Session) (start bool, stop, done chan struct{}) {
	// A session being deleted must not be re-armed. Delete clears the lesson and the flag but leaves the
	// room's Bot seats, so a hub tick or an in-flight seat write could otherwise mint a fresh loop on a
	// session that is gone from the store -- one nothing can stop, whose writer recreates the files Delete
	// just removed.
	if sess.deleted {
		return false, nil, nil
	}
	anyBots := false
	for _, rs := range sess.Room.Seats {
		if rs.Bot {
			anyBots = true
			break
		}
	}
	if !anyBots {
		if sess.botStop != nil {
			close(sess.botStop)
			sess.botStop = nil
		}
		sess.botRunning = false
		return false, nil, nil
	}
	if sess.botStop == nil {
		sess.botStop = make(chan struct{})
		sess.botDone = make(chan struct{})
	}
	if !sess.botRunning {
		sess.botRunning = true
		sess.botArmEpoch = sess.botEpoch
		return true, sess.botStop, sess.botDone
	}
	return false, sess.botStop, sess.botDone
}

// botTickFloor is the shortest wait the bot loop accepts. A step that returns a tiny
// wait (a reveal about to clear) must not turn the loop into a spin.
const botTickFloor = 50 * time.Millisecond

// runBot plays every seat a bot holds, one action per tick. It asks the engine for the
// seat's own projection and nothing else: the bot cannot know another hand, the tavern
// order or the seed, because the projection does not contain them.
//
// The timer, not a ticker: botStep returns how long the table needs, so the next action
// starts when the reveal clears rather than up to a whole pace late (0.9.8).
func (s *Store) runBot(sess *Session, stop, done chan struct{}) {
	timer := time.NewTimer(s.botInterval())
	defer timer.Stop()
	defer func() {
		// Close the channel THIS loop was armed with. Closing whatever `sess.botDone` happens to be let a
		// loop that outlived its stop close a successor's done channel, and the successor's stop then
		// returned immediately while it was still running.
		sess.mu.Lock()
		if done != nil {
			close(done)
		}
		if sess.botDone == done {
			sess.botDone = nil
		}
		sess.mu.Unlock()
	}()
	for {
		select {
		case <-stop:
			return
		case <-timer.C:
			wait := s.botStep(sess, stop)
			if wait < botTickFloor {
				wait = botTickFloor
			}
			timer.Reset(wait)
		}
	}
}

// botInterval is the wait between bot actions. A zero field (a hand-built Store in a
// test) falls back to the default rather than spinning.
func (s *Store) botInterval() time.Duration {
	if s.botPace > 0 {
		return s.botPace
	}
	return defaultBotPace
}

// botRefusalWait is the loop's answer to a refused step: how long to wait before looking
// again, and whether the refusal is one to report.
//
// Two refusals mean the position this decision was made against is gone, and a fresh look
// is the point: a sequence or an arm that moved under the step (ErrStaleSeq), and a turn
// that moved to another seat (ErrNotYourTurn). Both answer on the tick floor, and neither
// can repeat without the state moving again -- the next step either finds this seat on
// turn and acts, or finds another seat there and waits the pace -- so the floor cannot
// spin.
//
// Everything else is refused again by the same position: a policy step the rules reject
// (the policy reads the same view it just read and would name the same action), a table
// that is cancelled or back in a waiting room, a body that cannot be built. Those keep
// the pace, because retrying them on the floor would busy-tick until a human changed
// something -- and an illegal policy step would busy-tick forever. They are also the
// refusals worth reporting: the loop cannot get past them on its own.
func (s *Store) botRefusalWait(err error) (wait time.Duration, report bool) {
	if errors.Is(err, ErrStaleSeq) || errors.Is(err, ErrNotYourTurn) {
		return botTickFloor, false
	}
	return s.botInterval(), true
}

// botTurnLocked reports whose move it is, whether the reveal still owns the screen, and
// whether that seat is a bot. Caller holds sess.mu. wait is the reveal time left, and it
// is returned even when a bot may not act, so the loop can sleep exactly that long.
func (s *Store) botTurnLocked(sess *Session) (actor int, wait time.Duration, ok bool) {
	if sess.Game.Phase == engine.Won || sess.Game.Phase == engine.Lost {
		return -1, 0, false
	}
	if sess.Room != nil && (sess.Room.Cancelled || sess.Room.Lobby) {
		return -1, 0, false
	}
	if wait = s.revealWaitLocked(sess); wait > 0 {
		return -1, wait, false
	}
	actor = sess.Game.ActiveSeat
	if sess.Game.SeatChoice != nil {
		actor = sess.Game.SeatChoice.By
	}
	if sess.Room != nil {
		if actor < 0 || actor >= len(sess.Room.Seats) || !sess.Room.Seats[actor].Bot {
			return -1, 0, false
		}
	} else {
		if actor != 0 {
			return -1, 0, false
		}
	}
	return actor, 0, true
}

// botStep plays one bot action and returns how long to wait before the next look. A
// bot never acts while a reveal is on the table: the check runs before the projection
// and again just before the write, because a human action can land in between.
func (s *Store) botStep(sess *Session, stop chan struct{}) time.Duration {
	pace := s.botInterval()
	sess.mu.Lock()
	actor, wait, ok := s.botTurnLocked(sess)
	sess.mu.Unlock()
	if !ok {
		if wait > 0 {
			return wait
		}
		return pace
	}

	// The bot's whole world: this seat's projection, exactly as its browser would see it.
	p := s.ProjectFor(sess, actor)
	if !p.HasGame {
		return pace
	}
	obs, ok := bot.FromView(p.State)
	if !ok {
		return pace
	}
	// One bot, no ladder: the seat plays the shipped policy. It used to resolve a rung per
	// turn here; 1.0.0 removed the ladder because two of its four rungs were weaker than the
	// policy they replaced (docs/PLAN-1.0.0.md).
	act := bot.DefaultPolicy()(obs)

	// Still this seat's turn, and still the same moment.
	sess.mu.Lock()
	_, wait, still := s.botTurnLocked(sess)
	sess.mu.Unlock()
	if !still {
		if wait > 0 {
			return wait
		}
		return pace
	}

	// Two gates, and they answer different questions. p.Seq travels into the apply as expectedSeq, which
	// makes "a human cannot move while the bot thinks" an assertion rather than an argument: the lock is
	// released between the decision and the write, so without it a host reclaim in that gap was applied
	// over. The epoch answers the other half -- a step that starts *after* a hand-over, re-deal or delete
	// carries the post-mutation sequence and passes expectedSeq, so only the pre-mutation epoch can still
	// refuse it. A stale decision is not an error: the table moved, so this position is gone and the next
	// tick takes a fresh one.
	//
	// Tests only: forces a room-management write in the window between the decision and the
	// write. The hook runs with the session lock free, so it may call a store method that
	// takes it (a reclaim, a hand-over), the same kind of seam as projectHook.
	if s.botStepHook != nil {
		s.botStepHook(sess)
	}
	if _, _, _, err := s.applyForBot(sess, actor, p.Seq, stop, act); err != nil {
		// Every refusal is counted, and only the paced ones are logged: the floor path can be
		// taken at up to 20 Hz, so a line per refusal would be the hot path the counter exists
		// to avoid. botRefusalWait is the classification.
		refused := s.botRefused.Add(1)
		wait, report := s.botRefusalWait(err)
		if report && s.logf != nil {
			s.logf("bot seat %d: %s refused (%d since start): %v", actor, engine.ActionName(act), refused, err)
		}
		return wait
	}
	s.Publish(sess, "bot")
	return pace
}

// StartSoloBot arms the solo bot loop. It refuses a moved epoch, a session with no lesson and a deleted
// session -- under the same lock that arms -- because a guard read one lock earlier can be stale by the
// time the arm happens. Returns (started, stop, done); a refusal is (false, nil, nil), and an already
// running loop reports its own pair with started=false.
func (s *Store) StartSoloBot(sess *Session, epoch int64) (bool, chan struct{}, chan struct{}) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	// The caller read the epoch when it decided this request was allowed; a hand-over, a re-deal or a
	// delete since then has bumped it, and arming a loop now would put a bot behind a game it never saw.
	// The eligibility is checked HERE, under the same lock, not in the handler: a guard read one lock
	// earlier can be stale by the time the arm happens.
	if sess.deleted || epoch != sess.botEpoch || sess.Tutorial == "" {
		return false, nil, nil
	}
	if sess.botRunning {
		return false, sess.botStop, sess.botDone
	}
	sess.botStop = make(chan struct{})
	sess.botDone = make(chan struct{})
	sess.botRunning = true
	sess.botArmEpoch = sess.botEpoch
	return true, sess.botStop, sess.botDone
}

// BotEpoch reads the current bot epoch for a start request.
func (s *Store) BotEpoch(sess *Session) int64 {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.botEpoch
}

// StopSoloBot ends the solo bot loop and WAITS for it to leave. Signalling alone leaves a window in which a
// step already inside botStep lands after the hand-over: it takes its projection after the mutation, so it
// reads the POST-bump sequence and the stale check does not refuse it. Mutating first and stopping second
// closes the arm side; this wait closes the step side. The wait is bounded: a stuck loop must not wedge
// the caller.
func (s *Store) StopSoloBot(sess *Session) {
	sess.mu.Lock()
	stop, done := sess.botStop, sess.botDone
	if sess.botStop != nil {
		close(sess.botStop)
		sess.botStop = nil
	}
	sess.botRunning = false
	sess.mu.Unlock()
	if stop != nil && done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

// StopBots ends every running bot loop. A bot loop is a goroutine that keeps writing to the replay log,
// so a test that leaves one running races the removal of its temp directory -- and a shutdown that
// forgets them leaves writers alive behind a closed store.
func (s *Store) StopBots() {
	for _, sess := range s.sessionList() {
		sess.mu.Lock()
		stop := sess.botStop
		done := sess.botDone
		if sess.botStop != nil {
			close(sess.botStop)
			sess.botStop = nil
		}
		sess.botRunning = false
		sess.mu.Unlock()
		// Wait for the loop to actually return: signalling is not stopping, and a bot caught mid-step
		// would otherwise keep writing to a log this store is about to finish with.
		if stop != nil && done != nil {
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}
	}
}

// goStartBot launches the bot loop outside a critical section. A nil stop channel
// means no loop is needed, which is the common case.
//
// goStartBotLocked is the same launch for a caller that ALREADY holds sess.mu -- JoinRoom and TakeSeat
// call reconcile under that lock, and a locking wrapper there would deadlock the room on itself.
func goStartBotLocked(s *Store, sess *Session, start bool, stop, done chan struct{}) {
	if !start || stop == nil || done == nil {
		return
	}
	if sess.botStop != stop {
		return
	}
	go s.runBot(sess, stop, done)
}

func goStartBot(s *Store, sess *Session, start bool, stop, done chan struct{}) {
	if !start || stop == nil || done == nil {
		return
	}
	// The channels travel WITH the arm, from the locked section that made them. Re-reading sess.botDone
	// here let a launch that was already retired pick up a successor's done channel, so that successor's
	// own StopSoloBot waited on a channel somebody else had closed and returned before its loop stopped.
	sess.mu.Lock()
	current := sess.botStop == stop
	sess.mu.Unlock()
	if !current {
		// The arm was superseded before the launch. This pair was never handed to a loop, so closing its
		// done channel is safe and releases any StopSoloBot already waiting on it -- otherwise that stop
		// burns its full two-second bound over an arm that will never run.
		close(done)
		return
	}
	go s.runBot(sess, stop, done)
}

// resumeBotLoops starts a bot loop for every room on disk that still has one running in it,
// which is what a restart needs and what 1.0.0 forgot.
//
// A bot seat is a goroutine. The seat book survives a restart — RoomSeat.Bot is persisted —
// but a goroutine does not, and nothing on the load path asked the question again, so a
// mid-game room whose seats were held by bots sat still until somebody touched the seat book.
// In a room with no humans left, nobody ever does: the table waits forever.
//
// The in-memory fields (botStop, botRunning, revealUntil) are unexported and start clean on
// load, so reconcileBotsLocked sees "no loop" and hands back a start. Lobby and finished rooms
// are skipped; a bot cannot act in either.
func (s *Store) resumeBotLoops() {
	s.mu.RLock()
	ids := make([]string, 0, len(s.roomIndex))
	for _, id := range s.roomIndex {
		ids = append(ids, id)
	}
	s.mu.RUnlock()
	for _, id := range ids {
		sess, ok := s.Get(id)
		if !ok {
			continue
		}
		sess.mu.Lock()
		if sess.Room == nil || sess.Room.Lobby || sess.Room.Cancelled ||
			sess.Game.Phase == engine.Won || sess.Game.Phase == engine.Lost {
			sess.mu.Unlock()
			continue
		}
		anyBot := false
		for _, rs := range sess.Room.Seats {
			if rs.Bot {
				anyBot = true
				break
			}
		}
		if !anyBot {
			sess.mu.Unlock()
			continue
		}
		start, stop, done := reconcileBotsLocked(sess)
		sess.mu.Unlock()
		goStartBot(s, sess, start, stop, done)
	}
}

// botFillGrace is the configured grace, falling back to botFillAfter. A zero field
// means unset; only a test harness sets it, and only to a shorter value.
func (s *Store) botFillGrace() time.Duration {
	if s.botFill > 0 {
		return s.botFill
	}
	return botFillAfter
}

// sweepBotFill gives a bot the chair of every human seat that has been silent for
// the configured grace, when the room has the option on. It never touches the host
// seat: a bot cannot hold the menu. A rematch lobby has a finished game and fixed
// seats: bot fill would mark a dropped player's chair free for a newcomer to take
// while its owner still holds the credential (P1-1). It returns whether any seat changed.
func (s *Store) sweepBotFill(sess *Session) bool {
	now := s.now()
	sess.mu.Lock()
	if sess.Room == nil || sess.Room.Cancelled || sess.Room.Lobby || sess.Room.Rematch || !sess.Room.BotFill {
		sess.mu.Unlock()
		return false
	}
	changed := false
	grace := s.botFillGrace()
	for i := range sess.Room.Seats {
		rs := &sess.Room.Seats[i]
		if rs.Bot || rs.Left || rs.Seat == sess.Room.HostSeat {
			continue
		}
		if now.Sub(rs.LastSeen) > grace {
			rs.Bot = true
			changed = true
		}
	}
	start, stop, done := reconcileBotsLocked(sess)
	if changed {
		sess.Seq++
		sess.UpdatedAt = now
		s.enqueuePersistLocked(sess)
	}
	sess.mu.Unlock()
	goStartBot(s, sess, start, stop, done)
	return changed
}

// botFillAfter is the grace a silent seat gets before a bot takes its chair. The
// table stops for that long and no longer: a bad connection must not stall a game.
const botFillAfter = 60 * time.Second
