package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strconv"
	"time"

	"regicide/engine"
	"regicide/names"
)

// newSeatToken returns a 64-character hex token and its SHA-256 hash.
func newSeatToken() (token, hash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	token = hex.EncodeToString(buf)
	return token, hashToken(token), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// seatForLocked authenticates a token. The caller must hold sess.mu: TakeSeat and
// ReclaimSeat rewrite TokenHash in place, so an unlocked read can compare against a
// half-written hash (F-3).
func (sess *Session) seatForLocked(token string) (int, bool) {
	if sess.Room == nil || token == "" {
		return 0, false
	}
	want := hashToken(token)
	for _, seat := range sess.Room.Seats {
		if subtle.ConstantTimeCompare([]byte(seat.TokenHash), []byte(want)) == 1 {
			return seat.Seat, true
		}
	}
	return 0, false
}

// SeatFor authenticates a token against a room and returns the seat it belongs to.
func (sess *Session) SeatFor(token string) (int, bool) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.seatForLocked(token)
}

// seatNameLocked returns the name for a seat. The caller must hold sess.mu.
func seatNameLocked(sess *Session, seat int) string {
	if sess.Room == nil {
		return ""
	}
	for _, rs := range sess.Room.Seats {
		if rs.Seat == seat {
			return rs.Name
		}
	}
	return ""
}

// seatNamesLocked is the one read of the seat book a projection makes. Both halves of
// a projection -- the room view's seat list and the board's player rail -- are built
// from this map, so a rename cannot land between them and describe two tables. The
// caller must hold sess.mu.
func seatNamesLocked(sess *Session) map[int]string {
	if sess.Room == nil {
		return nil
	}
	names := make(map[int]string, len(sess.Room.Seats))
	for _, rs := range sess.Room.Seats {
		names[rs.Seat] = rs.Name
	}
	return names
}

// SeatName returns the assigned name for a seat, or "" for an unoccupied one.
func (sess *Session) SeatName(seat int) string {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return seatNameLocked(sess, seat)
}

// nextName hands out the next reserved name that is not already in use.
func (sess *Session) nextName() string {
	used := map[string]bool{}
	for _, s := range sess.Room.Seats {
		used[s.Name] = true
	}
	for _, name := range sess.Room.Reserved {
		if !used[name] {
			return name
		}
	}
	// The pool is far larger than MaxSeats, so this is unreachable in practice; a
	// seat is still never left anonymous.
	return names.Assign(sess.Room.Code+"-seat-"+strconv.Itoa(len(sess.Room.Seats)), 1)[0]
}

// JoinRoom adds a seat and returns its number and token.
func (s *Store) JoinRoom(sess *Session) (int, string, error) {
	return s.joinRoom(sess, "")
}

// JoinRoomWithAccount joins and binds the account in ONE critical section. The previous shape joined (which
// can renumber seats when a lobby chair closes) and then bound by seat NUMBER after the lock was released, so
// a concurrent kick could move the newcomer to a different chair between the two reads -- crediting this
// account to another player's seat, or to nobody (C16).
func (s *Store) JoinRoomWithAccount(sess *Session, sub string) (int, string, error) {
	return s.joinRoom(sess, sub)
}

// joinRoom adds the seat under the lock and then waits for its confirmed write: a join's
// answer hands out a seat token, so it may not be reported before the token is durable.
func (s *Store) joinRoom(sess *Session, bindSub string) (int, string, error) {
	seat, token, wait, err := s.joinRoomLocked(sess, bindSub)
	if err != nil {
		return 0, "", err
	}
	if err := wait.wait(); err != nil {
		return 0, "", err
	}
	return seat, token, nil
}

// joinRoomLocked does the mutation and returns the confirmed write to wait on once the
// lock is released. Every error path returns a nil wait.
func (s *Store) joinRoomLocked(sess *Session, bindSub string) (int, string, *writeWait, error) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.Room == nil {
		return 0, "", nil, ErrNoRoom
	}
	if sess.Room.Cancelled {
		return 0, "", nil, ErrCancelled
	}
	// A finished table is not a table to join. The host may still read its end sheet and
	// replay by code, but a newcomer must not take a bot/left chair into a won game. A room
	// waiting for a rematch is the exception the state exists for: it has bots and seats, and
	// joining it behaves exactly as joining a live table does — a bot's chair or a left one,
	// never a new chair (D-102 item 4).
	if !sess.Room.Lobby && !sess.Room.Rematch && (sess.Game.Phase == engine.Won || sess.Game.Phase == engine.Lost) {
		return 0, "", nil, ErrRoomStarted
	}
	now := s.now()

	// A dealt table still has one kind of free chair: a bot's, or a seat its player
	// left. Taking it is how the host's shared link lets a person replace a bot
	// mid-game without shrinking or resetting the table. A rematch lobby is dealt to, so it
	// lands here too: no chair is ever added to a room whose seats are fixed.
	if !sess.Room.Lobby {
		target := -1
		for i := range sess.Room.Seats {
			rs := &sess.Room.Seats[i]
			if !rs.Bot && !rs.Left {
				continue
			}
			// A rematch never sweeps a silent seat into a bot, so a bot-marked chair
			// there may still have an owner. Their credential outranks a join: a
			// newcomer with the room code must not displace a player who only lost
			// their stream (P1-1). A seat that left or was kicked has no token.
			if sess.Room.Rematch && rs.TokenHash != "" {
				continue
			}
			target = i
			break
		}
		if target < 0 {
			return 0, "", nil, ErrRoomStarted
		}
		token, hash, err := newSeatToken()
		if err != nil {
			return 0, "", nil, err
		}
		rs := &sess.Room.Seats[target]
		rs.Bot = false
		rs.Left = false
		rs.Kicked = false
		// The seat changes hands: the previous owner's account must not stay attached, or a win at this
		// table would be credited to the player who left it (and their loss erased).
		rs.AccountSub = ""
		// A rematch lobby is the one dealt state whose next deal has not happened yet, so a join there is
		// still "signed in before the deal" (ADR-016). Bind in the same critical section that picked the
		// chair: the join is the only place that knows which account just sat down (C16, T1.7). A live
		// dealt table stays unbindable -- crediting a chair taken over mid-game is mid-run adoption.
		if sess.Room.Rematch && bindSub != "" && !accountSeatedLocked(sess, bindSub) {
			rs.AccountSub = bindSub
		}
		rs.TokenHash = hash
		rs.Ready = true
		rs.LastSeen = now
		rs.RejoinKeyHash = ""
		rs.RejoinExpiry = time.Time{}
		start, stop, done := reconcileBotsLocked(sess)
		sess.Seq++
		sess.UpdatedAt = now
		wait := s.persistConfirmedLocked(sess)
		goStartBotLocked(s, sess, start, stop, done)
		return rs.Seat, token, wait, nil
	}

	if len(sess.Room.Seats) >= roomCapacity {
		return 0, "", nil, ErrRoomFull
	}
	seat := len(sess.Room.Seats)
	token, hash, err := newSeatToken()
	if err != nil {
		return 0, "", nil, err
	}
	// The account is bound here, under the same lock that picked the seat: one read, one write, no window
	// for a renumber to move it (C16). "" for a guest, and one sub may not hold two seats in this room.
	boundSub := ""
	if bindSub != "" && !accountSeatedLocked(sess, bindSub) {
		boundSub = bindSub
	}
	sess.Room.Seats = append(sess.Room.Seats, RoomSeat{
		// Sitting down is consent: a seat is ready unless its player says otherwise.
		// "Ready" exists so someone can hold the table while they fetch a drink, not
		// as a hurdle four people have to clear before the first card.
		Seat: seat, Name: sess.nextName(), TokenHash: hash, AccountSub: boundSub,
		Ready: true, JoinedAt: now, LastSeen: now,
	})
	sess.Seq++
	sess.UpdatedAt = now
	return seat, token, s.persistConfirmedLocked(sess), nil
}

// seatIndexLocked returns the slice index of a seat number, or -1. Caller holds
// sess.mu. Seat numbers are contiguous in a lobby and fixed after the deal.
func seatIndexLocked(sess *Session, seat int) int {
	for i := range sess.Room.Seats {
		if sess.Room.Seats[i].Seat == seat {
			return i
		}
	}
	return -1
}

// promoteHostLocked hands the crown to the lowest human seat that is still at the
// table. If nobody is left, the table is cancelled. Caller holds sess.mu.
func promoteHostLocked(sess *Session) {
	for _, rs := range sess.Room.Seats {
		if !rs.Left && !rs.Bot {
			sess.Room.HostSeat = rs.Seat
			return
		}
	}
	sess.Room.Cancelled = true
}

// removeSeatLocked takes a seat out of a lobby, or marks it left in a dealt game.
// A lobby removal renumbers the seats above it and returns the old-to-new map, so
// the caller can remap live streams. Caller holds sess.mu and persists afterwards.
func removeSeatLocked(sess *Session, target int, now time.Time) (remap map[int]int, err error) {
	i := seatIndexLocked(sess, target)
	if i < 0 {
		return nil, ErrSeatRequired
	}
	// Dealt-table semantics: the seat stays, its number stays, and everybody above it keeps
	// their token and their chair. A rematch lobby is a dealt table for this rule (D-102), so
	// leaving it can never renumber a seat or leave a lobby that cannot start.
	if !sess.Room.Lobby {
		rs := &sess.Room.Seats[i]
		rs.Left = true
		rs.Bot = false
		rs.TokenHash = ""
		rs.RejoinKeyHash = ""
		rs.RejoinExpiry = time.Time{}
		rs.LastSeen = now
		if target == sess.Room.HostSeat {
			promoteHostLocked(sess)
		}
		// A seat that chose to leave is exactly the "missing player" the table
		// option exists for: give it a bot at once rather than waiting 60 s.
		if sess.Room.BotFill && !sess.Room.Cancelled {
			rs.Bot = true
		}
		return nil, nil
	}
	// Lobby: physically remove the chair and close the gap. Seat numbers are what the
	// engine indexes, so a hole at deal time is not an option.
	sess.Room.Seats = append(sess.Room.Seats[:i], sess.Room.Seats[i+1:]...)
	remap = map[int]int{}
	for j := range sess.Room.Seats {
		old := sess.Room.Seats[j].Seat
		if old > target {
			sess.Room.Seats[j].Seat = old - 1
			remap[old] = old - 1
		}
	}
	if sess.Room.HostSeat == target {
		if len(sess.Room.Seats) == 0 {
			sess.Room.Cancelled = true
		} else {
			sess.Room.HostSeat = 0
		}
	} else if sess.Room.HostSeat > target {
		sess.Room.HostSeat--
	}
	if len(sess.Room.Seats) == 0 {
		sess.Room.Cancelled = true
	}
	return remap, nil
}

// LeaveSeat is a player choosing to leave. In a lobby the chair is freed; in a
// dealt game the seat stays (the rules never shrink) and is marked left.
func (s *Store) LeaveSeat(sess *Session, seat int) error {
	sess.mu.Lock()
	if sess.Room == nil {
		sess.mu.Unlock()
		return ErrNoRoom
	}
	if sess.Room.Cancelled {
		sess.mu.Unlock()
		return ErrCancelled
	}
	remap, err := removeSeatLocked(sess, seat, s.now())
	if err != nil {
		sess.mu.Unlock()
		return err
	}
	start, stop, done := reconcileBotsLocked(sess)
	sess.Seq++
	sess.UpdatedAt = s.now()
	s.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	goStartBot(s, sess, start, stop, done)
	s.remapStreams(sess, seat, remap)
	s.Publish(sess, "leave")
	return nil
}

// KickSeat is the host removing somebody. It uses the same chair rules as Leave:
// a lobby chair disappears, a dealt seat is left to a bot or the host's menu.
func (s *Store) KickSeat(sess *Session, hostSeat, target int) error {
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
	if target == hostSeat {
		sess.mu.Unlock()
		return ErrNotReady
	}
	remap, err := removeSeatLocked(sess, target, s.now())
	if err != nil {
		sess.mu.Unlock()
		return err
	}
	// The chair is Left so a bot or a newcomer can take it, but the record must know this was the host's
	// decision, not the player's: a kicked seat is filed as neither a win nor a loss (C11).
	// A rematch lobby is a dealt table here too, so a kick marks the chair instead of removing it.
	if !sess.Room.Lobby {
		if i := seatIndexLocked(sess, target); i >= 0 {
			sess.Room.Seats[i].Kicked = true
		}
	}
	start, stop, done := reconcileBotsLocked(sess)
	sess.Seq++
	sess.UpdatedAt = s.now()
	s.enqueuePersistLocked(sess)
	sess.mu.Unlock()
	goStartBot(s, sess, start, stop, done)
	s.remapStreams(sess, target, remap)
	s.Publish(sess, "kick")
	return nil
}

// SetReady marks a seat ready (or not) in the lobby. A rematch lobby refuses: no seat is
// un-ready when the previous deal was made (Start requires every seat ready and a join sets
// it), so the flag it kept is already the truth the next deal needs.
func (s *Store) SetReady(sess *Session, seat int, ready bool) (err error) {
	// The readiness the host sees is the board the next Start deals from, so the
	// answer may not precede its snapshot: enqueue under the lock, wait after it.
	var wait *writeWait
	sess.mu.Lock()
	defer func() {
		sess.mu.Unlock()
		if wait != nil && err == nil {
			err = wait.wait()
		}
	}()
	if sess.Room == nil {
		return ErrNoRoom
	}
	if !sess.Room.Lobby {
		return ErrRoomStarted
	}
	for i := range sess.Room.Seats {
		if sess.Room.Seats[i].Seat == seat {
			sess.Room.Seats[i].Ready = ready
			sess.Room.Seats[i].LastSeen = s.now()
			sess.Seq++
			sess.UpdatedAt = s.now()
			wait = s.persistConfirmedLocked(sess)
			return nil
		}
	}
	return ErrSeatRequired
}

// electHostLocked moves host authority to the lowest-numbered seat that is actually
// present, when the current host has been silent for takeAfter. D-60: a table must never
// be stranded by the one seat that holds every administrative action.
//
// It is called with sess.mu held, from the paths that already touch presence, so there is
// no window in which the room has no host. It reports whether authority moved.
func (s *Store) electHostLocked(sess *Session, now time.Time) bool {
	if sess.Room == nil || sess.Room.Lobby && len(sess.Room.Seats) < 2 {
		return false
	}
	host := sess.Room.HostSeat
	if host < 0 || host >= len(sess.Room.Seats) {
		return false
	}
	if now.Sub(sess.Room.Seats[host].LastSeen) <= takeAfter {
		return false // the host is still here, or barely gone
	}
	for _, rs := range sess.Room.Seats {
		if rs.Seat == host || rs.Bot || rs.Left {
			// A bot cannot hold the menu, and a seat that chose to leave has no device
			// to hold it either: its token is dead, so electing it strands the table
			// until the next election (P2-authority Q5).
			continue
		}
		if now.Sub(rs.LastSeen) > awayAfter {
			continue // away seats cannot inherit: the point is a present owner
		}
		sess.Room.HostSeat = rs.Seat
		sess.Seq++
		sess.UpdatedAt = now
		if sess.Game.Version != 0 {
			sess.Game.NoteEvent(engine.Event{
				Type: engine.EvHostChange, Seat: host, Amount: rs.Seat, Note: "host moved",
			})
		}
		s.enqueuePersistLocked(sess)
		return true
	}
	return false
}

// HandOverHost gives the crown to a named seat. The host may do this at any time; the
// target must be a present human, so the crown can never land on an empty chair or a bot.
func (s *Store) HandOverHost(sess *Session, hostSeat, target int) error {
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
	if target == hostSeat {
		return ErrNotReady
	}
	if target < 0 || target >= len(sess.Room.Seats) {
		return ErrNoRoom
	}
	rs := sess.Room.Seats[target]
	if rs.Bot || rs.Left {
		// The crown must land on somebody who can actually use it: a bot has no menu,
		// and a left seat's token is gone (P2-authority Q5).
		return ErrNotReady
	}
	now := s.now()
	if now.Sub(rs.LastSeen) > awayAfter {
		return ErrNotAway
	}
	previous := sess.Room.HostSeat
	sess.Room.HostSeat = target
	sess.Seq++
	sess.UpdatedAt = now
	if sess.Game.Version != 0 {
		sess.Game.NoteEvent(engine.Event{
			Type: engine.EvHostChange, Seat: previous, Amount: target, Note: "host handed over",
		})
	}
	s.enqueuePersistLocked(sess)
	return nil
}

// IdleFor reports how long a seat has been silent, and whether it is away or can
// be taken over.
func (s *Store) IdleFor(sess *Session, seat int) (time.Duration, bool, bool) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.Room == nil {
		return 0, false, false
	}
	for _, rs := range sess.Room.Seats {
		if rs.Seat != seat {
			continue
		}
		idle := s.now().Sub(rs.LastSeen)
		return idle, idle > awayAfter, idle > takeAfter
	}
	return 0, false, false
}

// TakeSeat hands an away seat to a new device and returns a fresh token. The old
// token stops working, which is what makes this safe: two devices can never both
// believe they own the seat.
func (s *Store) TakeSeat(sess *Session, hostSeat, target int) (token string, err error) {
	// The answer carries a fresh seat token, so this is a confirmed write: the deferred
	// call releases the lock first and only then waits for the job (D-99).
	var wait *writeWait
	sess.mu.Lock()
	defer func() {
		sess.mu.Unlock()
		if wait != nil && err == nil {
			err = wait.wait()
		}
	}()
	if sess.Room == nil {
		return "", ErrNoRoom
	}
	if sess.Room.Cancelled {
		// Every other lifecycle route refuses a closed table; this one used to mint a
		// fresh token for a room nobody can play (P2-authority Q5).
		return "", ErrCancelled
	}
	if hostSeat != sess.Room.HostSeat {
		return "", ErrNotHost
	}
	if target == hostSeat {
		return "", ErrNotReady
	}
	for i := range sess.Room.Seats {
		if sess.Room.Seats[i].Seat != target {
			continue
		}
		rs := &sess.Room.Seats[i]
		// A left seat, or one a bot already holds, is free at once. A merely silent
		// seat keeps the five-minute reconnect window.
		if !rs.Left && !rs.Bot && s.now().Sub(rs.LastSeen) < takeAfter {
			return "", ErrNotAway
		}
		token, hash, err := newSeatToken()
		if err != nil {
			return "", err
		}
		rs.TokenHash = hash
		rs.Left = false
		rs.Bot = false
		rs.Kicked = false
		// The seat changes hands, so the previous owner's account must not stay attached: a win at this
		// table would otherwise be credited to the player the host handed the chair away from. This is the
		// same clear the mid-game join does; the take path was missing it.
		rs.AccountSub = ""
		// One owner at a time: a live reconnect link dies with the takeover.
		rs.RejoinKeyHash = ""
		rs.RejoinExpiry = time.Time{}
		rs.LastSeen = s.now()
		start, stop, done := reconcileBotsLocked(sess)
		goStartBotLocked(s, sess, start, stop, done)
		sess.Seq++
		sess.UpdatedAt = s.now()
		wait = s.persistConfirmedLocked(sess)
		return token, nil
	}
	return "", ErrSeatRequired
}

// SeatInvite mints a one-time reconnect link for an away seat. The host is the only
// seat that may do this, and the link is the only way back for a player who lost
// their browser: it carries a key, not the seat token (D-42).
func (s *Store) SeatInvite(sess *Session, hostSeat, target int) (key string, expiry time.Time, err error) {
	// The answer hands out a one-time reconnect key: a credential, so the write is
	// confirmed and the wait happens after the deferred unlock.
	var wait *writeWait
	sess.mu.Lock()
	defer func() {
		sess.mu.Unlock()
		if wait != nil && err == nil {
			err = wait.wait()
		}
	}()
	if sess.Room == nil {
		return "", time.Time{}, ErrNoRoom
	}
	if sess.Room.Cancelled {
		return "", time.Time{}, ErrCancelled
	}
	if hostSeat != sess.Room.HostSeat {
		return "", time.Time{}, ErrNotHost
	}
	if target == hostSeat {
		return "", time.Time{}, ErrNotReady
	}
	for i := range sess.Room.Seats {
		if sess.Room.Seats[i].Seat != target {
			continue
		}
		key, hash, err := newSeatToken()
		if err != nil {
			return "", time.Time{}, err
		}
		expiry = s.now().Add(rejoinTTL)
		sess.Room.Seats[i].RejoinKeyHash = hash
		sess.Room.Seats[i].RejoinExpiry = expiry
		sess.Seq++
		sess.UpdatedAt = s.now()
		wait = s.persistConfirmedLocked(sess)
		return key, expiry, nil
	}
	return "", time.Time{}, ErrSeatRequired
}

// ReclaimSeat trades a live reconnect key for a fresh seat token. The old token
// dies, so the returning player and the device they left cannot both act.
func (s *Store) ReclaimSeat(sess *Session, target int, key string) (token string, err error) {
	// The answer carries the new seat token, so the write is confirmed: unlock first,
	// then wait for the job.
	var wait *writeWait
	sess.mu.Lock()
	defer func() {
		sess.mu.Unlock()
		if wait != nil && err == nil {
			err = wait.wait()
		}
	}()
	if sess.Room == nil {
		return "", ErrNoRoom
	}
	if sess.Room.Cancelled {
		return "", ErrCancelled
	}
	if len(key) < 16 {
		return "", ErrBadKey
	}
	want := hashToken(key)
	for i := range sess.Room.Seats {
		seat := &sess.Room.Seats[i]
		if seat.Seat != target {
			continue
		}
		if seat.RejoinKeyHash == "" || s.now().After(seat.RejoinExpiry) {
			return "", ErrBadKey
		}
		if subtle.ConstantTimeCompare([]byte(seat.RejoinKeyHash), []byte(want)) != 1 {
			return "", ErrBadKey
		}
		token, hash, err := newSeatToken()
		if err != nil {
			return "", err
		}
		seat.TokenHash = hash
		seat.RejoinKeyHash = ""
		seat.RejoinExpiry = time.Time{}
		seat.LastSeen = s.now()
		// The player is back. TouchSeat has always cleared these; reclaim did not, so a seat reclaimed
		// through its reconnect link stayed Left -- and this player's own win was then filed as a loss with
		// no medal (C9). Kicked is cleared too: coming back is not being kicked.
		seat.Left = false
		seat.Bot = false
		seat.Kicked = false
		sess.Seq++
		sess.UpdatedAt = s.now()
		start, stop, done := reconcileBotsLocked(sess)
		goStartBotLocked(s, sess, start, stop, done)
		wait = s.persistConfirmedLocked(sess)
		return token, nil
	}
	return "", ErrSeatRequired
}

// ActAsSeat records that a server-authenticated request from a seat proves a person is behind it. A seat that a
// bot was holding becomes the human's again -- without bumping Seq, because nothing about the board changed and
// the action that follows is the frame that matters.
//
// This closes the gap hy4 named: a retained seat token could POST an action for a bot-held seat, which went
// straight through ApplyFor and left the seat marked "bot" to everyone while a human played it. Acting is
// presence, the same rule TouchSeat has always applied to a poll.
func (s *Store) ActAsSeat(sess *Session, seat int) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	i := seatIndexLocked(sess, seat)
	if i < 0 || sess.Room == nil {
		return
	}
	rs := &sess.Room.Seats[i]
	if !rs.Bot && !rs.Left && !rs.Kicked {
		return
	}
	rs.Bot = false
	rs.Left = false
	rs.Kicked = false
	rs.LastSeen = s.now()
	sess.UpdatedAt = s.now()
	start, stop, done := reconcileBotsLocked(sess)
	goStartBotLocked(s, sess, start, stop, done)
	s.enqueuePersistLocked(sess)
}

// accountSeatedLocked reports whether sub already holds a seat in this room. One account, one seat:
// two seats for one sub produced two records with the same RunID, and the dedupe kept whichever came
// first (C8). Caller holds sess.mu.
func accountSeatedLocked(sess *Session, sub string) bool {
	for i := range sess.Room.Seats {
		if sess.Room.Seats[i].AccountSub == sub {
			return true
		}
	}
	return false
}

// BindSeatAccountInLobby binds an account to a seat only while the room is still a lobby. Checking the
// lobby and setting the account under one lock is the whole point: read it in one place and set it in
// another and a host's Start can close the lobby in between, which turns a legitimate lobby join into
// mid-run adoption.
func (s *Store) BindSeatAccountInLobby(sess *Session, seat int, sub string) bool {
	if sub == "" {
		return false
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	i := seatIndexLocked(sess, seat)
	// A rematch lobby refuses: an account is bound before a deal, and the seats of a table
	// that has been dealt keep the owners they finished with (ADR-016).
	if i < 0 || sess.Room == nil || !sess.Room.Lobby {
		return false
	}
	// One account, one seat. Two seats for one sub produced two records with the same RunID, and the
	// dedupe kept whichever came first -- so a win on the second seat could be dropped and a loss on the
	// first seat charged instead (C8).
	for j := range sess.Room.Seats {
		if j != i && sess.Room.Seats[j].AccountSub == sub {
			return false
		}
	}
	sess.Room.Seats[i].AccountSub = sub
	s.enqueuePersistLocked(sess)
	return true
}

// SetSeatAccount binds an account sub to a seat (ADR-016). Caller may pass "" to clear.
func (s *Store) SetSeatAccount(sess *Session, seat int, sub string) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	i := seatIndexLocked(sess, seat)
	if i < 0 || sess.Room == nil {
		return
	}
	// The lobby-only rule belongs here, not only at the call sites: the one caller that sets a sub today
	// does it in the lobby, and the take path clears with "". A guard read only at call sites is how the
	// missing clear happened before (C12). A rematch lobby is not a lobby for this rule: the seats keep
	// the owners they played with.
	if sub != "" && !sess.Room.Lobby {
		return
	}
	sess.Room.Seats[i].AccountSub = sub
	s.enqueuePersistLocked(sess)
}
