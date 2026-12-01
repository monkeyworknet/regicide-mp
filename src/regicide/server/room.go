package server

import (
	"crypto/rand"
	"errors"
	"strconv"
	"strings"
	"time"

	"regicide/engine"
	"regicide/names"
)

// Co-op rules of engagement (docs/MP-PLAN.md, D-32):
//
//   - a co-op room plays with one of two card sets, because four hands and a seat
//     rail need the screen more than the art does;
//   - a player never types a name (D-38): the server assigns a royal one;
//   - a room is a Session, so persistence, GC and the single-writer discipline are
//     the ones that already exist.

// coopThemeOrder is the only card sets a co-op room may use, in the order the lobby
// shows them. The membership map is derived from it, so the two cannot drift.
var coopThemeOrder = []string{"official", "simple", "8bit", "pokemon"}

var coopThemes = func() map[string]bool {
	m := make(map[string]bool, len(coopThemeOrder))
	for _, id := range coopThemeOrder {
		m[id] = true
	}
	return m
}()

// CoopTheme reports whether a theme may be used for a multi-seat game.
func CoopTheme(theme string) bool { return coopThemes[theme] }

// pendingGame remembers how a lobby was configured so Start can build the game.
type pendingGame struct {
	Theme     string             `json:"theme"`
	Rules     engine.RuleOptions `json:"rules"`
	Seed      string             `json:"seed,omitempty"`
	OpenHands bool               `json:"openHands,omitempty"`
	// Jokers is the pair the host's browser asked for, resolved at the deal
	// against whatever theme the table finally plays. JokersCustom marks a hand
	// pick, which outranks the set's generated pair.
	Jokers       []string `json:"jokers,omitempty"`
	JokersCustom bool     `json:"jokersCustom,omitempty"`
}

// RoomSeat is one occupied seat. The raw token is never stored: only its hash.
type RoomSeat struct {
	Seat      int       `json:"seat"`
	Name      string    `json:"name"`
	TokenHash string    `json:"tokenHash"`
	Ready     bool      `json:"ready"`
	JoinedAt  time.Time `json:"joinedAt"`
	LastSeen  time.Time `json:"lastSeen"`
	// Bot marks a seat a bot is holding because its player went away (T7.5). It is set
	// by the host, or automatically when the table opted into bots filling missing
	// seats, and it is visible to everyone: a table must never wonder whether it is
	// playing a person.
	Bot bool `json:"bot,omitempty"`
	// Left marks a seat whose player left a dealt game on purpose. The seat stays in
	// the table (the rules never shrink) but has no owner until the host gives it to
	// a bot or a new device.
	Left bool `json:"left,omitempty"`
	// Kicked marks a seat the host removed from a dealt table. It is Left for the chair's purposes (a bot
	// may hold it) but it is NOT the player's choice, so the run is recorded for neither a win nor a loss
	// (C11): the host must not be able to tax someone's record.
	Kicked     bool   `json:"kicked,omitempty"`
	AccountSub string `json:"accountSub,omitempty"`

	// RejoinKeyHash is set while the host is holding a reconnect link open for this
	// seat (D-42). The key itself lives only in the host's browser: the server keeps
	// a hash and a deadline, so a stolen session file cannot be used to take a seat.
	RejoinKeyHash string    `json:"rejoinKeyHash,omitempty"`
	RejoinExpiry  time.Time `json:"rejoinExpiry,omitempty"`
}

// roomCapacity is the size of the waiting room, not a promise to the engine: a
// table starts with however many people actually sat down (2 to 4), and the rules
// for that number are derived when the game is dealt (D-40).
const roomCapacity = 4

// roomIdleTTL is how long a table lives without a write. The front page drops it at
// the hour, and the GC deletes the session (so a rejoin code stops working) within a
// minute after that. Finished tables leave the listing at once; they are kept only
// until this TTL so the end sheet and the replay can still be read.
const roomIdleTTL = time.Hour

// roomCapacity is also the pool of names reserved up front, so a full table never
// repeats a name.

// RoomInfo is the lobby and seat book for a co-op game.
type RoomInfo struct {
	// Cancelled ends the table for everyone: the host closed it, and the other
	// seats must be told why instead of hitting a 404 when the file is gone.
	Cancelled bool   `json:"cancelled,omitempty"`
	Code      string `json:"code"`
	HostSeat  int    `json:"hostSeat"`
	MaxSeats  int    `json:"maxSeats"`
	Lobby     bool   `json:"lobby"`
	// Rematch marks a table whose game is over and whose seats are waiting for the next
	// deal (D-102). It is NOT a second spelling of Lobby: Lobby stays what it always was,
	// a room that has never been dealt, and a rematch room keeps its seats, its tokens,
	// its names and the finished game. Every path that asks "is this a waiting room?"
	// therefore has to ask this question too, and the ones that ask "are the chairs
	// fixed?" must answer yes here.
	Rematch bool `json:"rematch,omitempty"`
	// AllowWatch is the host's switch for spectators. Off means the watch endpoints
	// answer 403 and any open watcher is dropped on its next request.
	AllowWatch bool `json:"allowWatch"`
	// WatchHands lets a spectator look at a player's hand, one player at a time, by
	// viewing the board as if they were that player (D-45). Off by default: an
	// audience that can read every hand changes what the table is playing.
	WatchHands bool `json:"watchHands"`
	// BotFill gives a silent seat a bot after 60 s, and gives a left or kicked seat
	// a bot immediately. A bot seat is always replaceable by a human who joins with
	// the room code. Off means the table waits for its owner (D-41).
	BotFill bool       `json:"botFill"`
	Seats   []RoomSeat `json:"seats"`
	// Reserved holds the names this room will hand out, one per seat in join
	// order. Assigning them up front keeps a four-seat table free of repeats.
	Reserved []string `json:"reserved,omitempty"`
}

// Room-level refusals a client has to understand.
var (
	ErrRoomFull     = errors.New("room_full")
	ErrRoomStarted  = errors.New("game_started")
	ErrNotHost      = errors.New("not_host")
	ErrNotReady     = errors.New("not_ready")
	ErrSeatRequired = errors.New("seat_required")
	ErrNotYourTurn  = errors.New("not_your_turn")
	ErrBadTheme     = errors.New("bad_theme")
	ErrNotAway      = errors.New("seat_not_away")
	ErrBadKey       = errors.New("bad_rejoin_key")
	ErrCancelled    = errors.New("game_cancelled")
	ErrWatchOff     = errors.New("watching_disabled")
	ErrWatchFull    = errors.New("watchers_full")
	ErrNoRoom       = errors.New("room_not_found")
)

// newRoomCode returns a 5-character code from the Crockford alphabet: no I, L, O
// or U, because those are the characters a spoken code gets wrong.
// roomCodeFn is the code generator. Tests replace it to force a collision, which is
// the only way to exercise F-26 on purpose: 32^5 codes never collide by accident.
var roomCodeFn = newRoomCode

// testInCodeWindow, when set, runs between choosing the code and registering the room.
// The test asserts the store lock is still held there, which is the whole of F-26: the
// choice and the registration must be one critical section.
var testInCodeWindow func()

func newRoomCode() (string, error) {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	buf := make([]byte, 5)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, len(buf))
	for i, b := range buf {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out), nil
}

// CreateRoom starts a lobby and returns its host seat and token. The host is seat
// 0 and holds no cards until the game starts.
func (s *Store) CreateRoom(theme string, rules engine.RuleOptions, openHands bool, seed string) (*Session, int, string, error) {
	return s.CreateRoomWith(theme, rules, openHands, seed, JokerPick{})
}

// CreateRoomWith is CreateRoom plus the host browser's Jester request.
func (s *Store) CreateRoomWith(theme string, rules engine.RuleOptions, openHands bool, seed string, pick JokerPick) (*Session, int, string, error) {
	if !CoopTheme(theme) {
		return nil, 0, "", ErrBadTheme
	}
	code, err := roomCodeFn()
	if err != nil {
		return nil, 0, "", err
	}
	// The code is chosen and the room registered under one hold of the store lock.
	// Choosing it here and registering it 40 lines later let two creators pick the
	// same free code: the second insert overwrote roomIndex, orphaning the first room
	// by code (F-26).
	s.mu.Lock()
	for s.roomIndex[code] != "" {
		if code, err = roomCodeFn(); err != nil {
			s.mu.Unlock()
			return nil, 0, "", err
		}
	}

	sess := &Session{
		ID:        newID(),
		CreatedAt: s.now(),
		UpdatedAt: s.now(),
		cache:     map[string]cachedAction{},
		watchers:  map[string]*Watcher{},
		Room: &RoomInfo{
			Code:       code,
			HostSeat:   0,
			MaxSeats:   roomCapacity,
			Lobby:      true,
			AllowWatch: true,
			// A table that fills a silent seat with a bot keeps a group game from
			// stalling on one bad connection. The host may switch it off in the lobby.
			BotFill:  true,
			Reserved: names.Assign(code, roomCapacity),
		},
		Pending: &pendingGame{Theme: theme, Rules: rules, Seed: strings.TrimSpace(seed), OpenHands: openHands, Jokers: pick.Pair, JokersCustom: pick.Custom},
	}
	token, hash, err := newSeatToken()
	if err != nil {
		// The store lock was taken for the code reservation above; returning with it
		// held would wedge every later room operation.
		s.mu.Unlock()
		return nil, 0, "", err
	}
	sess.Room.Seats = []RoomSeat{{
		Seat: 0, Name: sess.Room.Reserved[0], TokenHash: hash,
		Ready: true, JoinedAt: s.now(), LastSeen: s.now(),
	}}

	if testInCodeWindow != nil {
		testInCodeWindow()
	}
	// Still holding s.mu from the code reservation above.
	s.sess[sess.ID] = sess
	s.roomIndex[code] = sess.ID
	s.mu.Unlock()
	// The host is handed a seat token and the lobby it acts on, so this snapshot is a
	// confirmed write: queued under the session lock, waited for outside it.
	sess.mu.Lock()
	wait := s.persistConfirmedLocked(sess)
	sess.mu.Unlock()
	if err := wait.wait(); err != nil {
		return nil, 0, "", err
	}
	return sess, 0, token, nil
}

// remapStreams closes a removed seat's stream and renumbers everybody above it.
// It runs outside sess.mu, which is why it takes copies of the facts it needs.
func (s *Store) remapStreams(sess *Session, removed int, remap map[int]int) {
	sess.mu.Lock()
	h := sess.hub
	sess.mu.Unlock()
	if h == nil {
		return
	}
	h.dropSeat(removed, "seat_removed")
	if len(remap) > 0 {
		h.renumber(remap)
	}
}

// SetRoomRules changes the rule switches a lobby will deal with. Host only, and
// only before the deal: rules are frozen per run.
func (s *Store) SetRoomRules(sess *Session, hostSeat int, rules engine.RuleOptions) (err error) {
	// The answer is the lobby the host sets and then deals from, so the snapshot is
	// confirmed: enqueue under the lock, wait after the deferred unlock (D-99).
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
	if sess.Room.Cancelled {
		return ErrCancelled
	}
	if hostSeat != sess.Room.HostSeat {
		return ErrNotHost
	}
	// A rematch lobby is a dealt table for the settings: it plays on with the rules the
	// finished game used, and the switches belong to a room that has never been dealt.
	if !sess.Room.Lobby {
		return ErrRoomStarted
	}
	if sess.Pending == nil {
		return ErrNotReady
	}
	// The solo Jester is a single-player power; a room ignores it.
	rules.SoloJester = false
	sess.Pending.Rules = rules
	sess.Seq++
	sess.UpdatedAt = s.now()
	wait = s.persistConfirmedLocked(sess)
	return nil
}

// SetRoomTheme changes the card set the next deal uses. Host only, and only before
// the deal: the deck is frozen per run, like the rules (decision 8).
func (s *Store) SetRoomTheme(sess *Session, hostSeat int, theme string) error {
	return s.SetRoomThemeWith(sess, hostSeat, theme, JokerPick{})
}

// SetRoomThemeWith is SetRoomTheme plus the host browser's Jester request. A nil
// pick (a caller that does not care) keeps the request on file; a list replaces it,
// and an empty list clears it. The deal resolves whatever is on file against the new
// theme, so a generated pair follows the deck and a hand pick stays put.
func (s *Store) SetRoomThemeWith(sess *Session, hostSeat int, theme string, pick JokerPick) (err error) {
	// Same board as the rules: a restart just after the answer must not deal the
	// old deck. Enqueue under the lock, wait after the deferred unlock.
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
	if sess.Room.Cancelled {
		return ErrCancelled
	}
	if hostSeat != sess.Room.HostSeat {
		return ErrNotHost
	}
	// Same rule as the table settings: the deck is frozen per run, and a rematch lobby is
	// waiting for its own run with the deck the finished one played.
	if !sess.Room.Lobby {
		return ErrRoomStarted
	}
	if sess.Pending == nil {
		return ErrNotReady
	}
	theme = strings.ToLower(strings.TrimSpace(theme))
	if !CoopTheme(theme) {
		return ErrBadTheme
	}
	sess.Pending.Theme = theme
	if pick.Pair != nil {
		sess.Pending.Jokers = pick.Pair
		sess.Pending.JokersCustom = pick.Custom
	}
	sess.Seq++
	sess.UpdatedAt = s.now()
	wait = s.persistConfirmedLocked(sess)
	return nil
}

// maxWatchers bounds the presence budget: each spectator holds a stream and posts
// cursor frames, and eight is far more than a LAN table needs.
const maxWatchers = 8

// Watcher is one spectator. The id is ephemeral and lives only in memory: a
// spectator has no seat, no hand and nothing to persist.
type Watcher struct {
	ID       string
	JoinedAt time.Time
	LastSeen time.Time
	// Cursor is the last normalised pointer position this spectator sent, so the
	// relay can include it without another round trip.
	Cursor Cursor
	// LastCursor is when a frame was last accepted; the floor is measured from it.
	LastCursor time.Time
}

// Cursor is one pointer frame: a position the whole table shares.
//
// X and Y are fractions of the BOARD, so a dot follows the pointer over the royal, the
// tavern and the discard as well as the felt (playtest 3, note 5). Mark still names the
// felt mark the pointer is over (-1 for none) with MX, MY inside it: that pair is what
// makes "over the smiley" the same place on a phone and on a desktop (D-51, D-58), and
// a receiver resolves the mark against its own layout before falling back to X/Y.
type Cursor struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Mark   int     `json:"mark"`
	MX     float64 `json:"mx"`
	MY     float64 `json:"my"`
	Hidden bool    `json:"hidden,omitempty"`
	At     int64   `json:"at,omitempty"`
}

// Normalised returns the cursor with every fraction clamped to the board and the mark
// range checked. A stray value must never widen the board.
func (c Cursor) Normalised() Cursor {
	c.X = clamp01(c.X)
	c.Y = clamp01(c.Y)
	c.MX = clamp01(c.MX)
	c.MY = clamp01(c.MY)
	if c.Mark < -1 || c.Mark >= feltMarks {
		c.Mark = -1
	}
	return c
}

// feltMarks is how many landmarks the table has (D-51). A pointer frame naming a mark
// outside this range is treated as naming none.
const feltMarks = 4

// AddWatcher registers a spectator and returns its ephemeral id.
func (s *Store) AddWatcher(sess *Session) (string, error) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.Room == nil {
		return "", ErrNoRoom
	}
	// A finished table takes no new spectator, and that covers a rematch lobby: the board on
	// screen is the game that is over, not a game to watch (D-102).
	if !sess.Room.Lobby && (sess.Game.Phase == engine.Won || sess.Game.Phase == engine.Lost) {
		return "", ErrRoomStarted
	}
	if !sess.Room.AllowWatch {
		return "", ErrWatchOff
	}
	if len(sess.watchers) >= maxWatchers {
		s.pruneWatchersLocked(sess, s.now())
		if len(sess.watchers) >= maxWatchers {
			return "", ErrWatchFull
		}
	}
	if sess.watchers == nil {
		sess.watchers = map[string]*Watcher{}
	}
	id := newID()
	sess.watchers[id] = &Watcher{ID: id, JoinedAt: s.now(), LastSeen: s.now()}
	return id, nil
}

// WatcherAuth reports whether a watch id is live (and drops it if watching was
// switched off after it joined).
func (s *Store) WatcherAuth(sess *Session, id string) bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return s.watcherAuthLocked(sess, id)
}

// defaultBotPace is deliberately slower than a person: the table should be watchable,
// and a bot that answers instantly looks like a bug. It must also outlast the table
// reveal, or the bot's next action arrives while the last one is still flying and the
// defence is never seen. The reveal holds 1.4 s and flies 0.42 s; the extra 0.5 s is the
// pause the playtest asked for after the fade, so one bot move is one readable beat.
const defaultBotPace = 2400 * time.Millisecond

// DropWatcherIfAuth removes a watcher only if its id authenticates, in one critical
// section: two calls let a slot be re-added between the check and the drop.
func (s *Store) DropWatcherIfAuth(sess *Session, id string) bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if !s.watcherAuthLocked(sess, id) {
		return false
	}
	delete(sess.watchers, id)
	if sess.hub != nil {
		sess.hub.dropWatcher(id)
	}
	return true
}

// watcherTTL is how long a silent spectator keeps its slot. The client sends a ping
// with every read, so a live tab never gets near it.
const watcherTTL = 60 * time.Second

// watcherAuthLocked reports whether a watch id is live. Caller holds sess.mu. It is a
// method so it can read the store's clock, which tests inject.
func (s *Store) watcherAuthLocked(sess *Session, id string) bool {
	if sess.Room == nil || !sess.Room.AllowWatch || id == "" {
		return false
	}
	w, ok := sess.watchers[id]
	if !ok {
		return false
	}
	// An expired slot is nobody's: it frees a seat at the window for someone else.
	if s.now().Sub(w.LastSeen) > watcherTTL {
		delete(sess.watchers, id)
		return false
	}
	return true
}

// pruneWatchersLocked drops spectators that went quiet. Caller holds sess.mu.
func (s *Store) pruneWatchersLocked(sess *Session, now time.Time) {
	for id, w := range sess.watchers {
		if now.Sub(w.LastSeen) > watcherTTL {
			if sess.hub != nil {
				// The hub keeps the last pointer per watch id; a pruned watcher's entry
				// used to live for ever, drawing a ghost dot on every table (X3).
				sess.hub.dropWatcher(id)
			}
			delete(sess.watchers, id)
		}
	}
}

// touchWatcherLocked stamps a spectator as alive. Caller holds sess.mu.
func (s *Store) touchWatcherLocked(sess *Session, id string, now time.Time) {
	if w, ok := sess.watchers[id]; ok {
		w.LastSeen = now
	}
}

// TouchWatcher stamps a spectator as alive.
func (s *Store) TouchWatcher(sess *Session, id string) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	s.touchWatcherLocked(sess, id, s.now())
}

// cursorFloor is the shortest interval between two accepted pointer frames from one
// client. Twelve frames a second is faster than a pointer can be followed and far
// slower than a loop can post (F-5).
// cursorFloor bounds how often one seat may move its dot: 25 frames a second is well
// above a hand's speed and far below the client's own 30 Hz ceiling, so the floor is a
// guard rather than the thing that sets the feel.
const cursorFloor = 40 * time.Millisecond

// SetWatcherCursor stores the last pointer frame from a spectator. It returns
// ok=false when the watcher may not draw at all, and applied=false when the frame is
// inside the floor: a flood is dropped, not answered with an error, so a fast client
// costs one map lookup instead of a response.
func (s *Store) SetWatcherCursor(sess *Session, id string, c Cursor) (applied, ok bool) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	w, found := sess.watchers[id]
	if !found || sess.Room == nil || !sess.Room.AllowWatch {
		return false, false
	}
	now := s.now()
	if !w.LastCursor.IsZero() && now.Sub(w.LastCursor) < cursorFloor {
		return false, true
	}
	w.Cursor = c
	w.Cursor.At = now.UnixMilli()
	w.LastSeen = now
	w.LastCursor = now
	return true, true
}

// DropWatcher forgets a spectator that left.
func (s *Store) DropWatcher(sess *Session, id string) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	delete(sess.watchers, id)
}

// WatcherCount is how many people are watching.
func (s *Store) WatcherCount(sess *Session) int {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	s.pruneWatchersLocked(sess, s.now())
	return len(sess.watchers)
}

// SetWatchSettings is the host's spectator switch: on or off, and whether a
// spectator may look at hands.
func (s *Store) SetWatchSettings(sess *Session, hostSeat int, allowed, hands bool) error {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.Room == nil {
		return ErrNoRoom
	}
	if hostSeat != sess.Room.HostSeat {
		return ErrNotHost
	}
	sess.Room.AllowWatch = allowed
	// Hands cannot be open in a room nobody may watch.
	sess.Room.WatchHands = allowed && hands
	if !allowed {
		sess.watchers = map[string]*Watcher{}
	}
	sess.Seq++
	sess.UpdatedAt = s.now()
	s.enqueuePersistLocked(sess)
	return nil
}

// Projection is one viewer's whole view of a table, taken under a single lock.
//
// It exists because the parts used to be fetched separately — ViewFor here, viewRoom
// there — and every gap between them was a frame in which a seat could be taken over,
// a watcher switched off, or a room cancelled. Handlers must not read sess.Room or
// sess.Game themselves (F-3, F-11, F-13).
type Projection struct {
	Seq        int
	State      engine.ClientState
	HasGame    bool
	Lobby      bool
	Room       *publicRoom
	Seat       int
	Spectator  bool
	WatchingAs int
	// StateBehind says a session snapshot was dropped and the saved file is older
	// than this projection until a later snapshot lands (T2.4). It is set for a seat
	// only: a spectator holds no seat and is not owed the table's save state.
	StateBehind bool
}

// projectLocked builds the projection. The caller holds sess.mu, and the returned
// values are copies: nothing in them points back into the session.
func (s *Store) projectLocked(sess *Session, seat int, spectator bool, as int, now time.Time) Projection {
	// One read of the seat book for the whole projection. The room view and the board's
	// player rail are both named from this map, so they cannot disagree: the previous
	// shape read the book once here and again when it named the rail, and a rename in
	// between produced a response that described two different tables (F-3).
	names := seatNamesLocked(sess)
	p := Projection{Seat: seat, Spectator: spectator, WatchingAs: -1, StateBehind: !spectator && sess.stateBehindLocked()}
	if sess.Room != nil {
		// A rematch lobby is NOT a lobby for this flag: its board is the finished game, which
		// the end sheet and the log reader must still be able to show (D-102). It travels as a
		// normal projection, and the room view says rematch so a client can tell the two apart.
		p.Lobby = sess.Room.Lobby
	}
	p.Room = viewRoomLocked(sess, seat, now, names)
	// Tests only: forces a rename in the window a two-read projection would expose.
	if s.projectHook != nil {
		s.projectHook(sess)
	}
	// The sequence belongs to the room, not to the game: a lobby has one too, and a
	// client that is about to deal needs it (F-33).
	p.Seq = sess.Seq
	if p.Lobby {
		// A lobby has no game to project; the room view is the whole answer.
		return p
	}
	// F-17: a cancelled table has no board for a spectator. A seat keeps its last board
	// (the table can still be read, and the reason is on the room view); a spectator
	// used to keep receiving a live-looking one, which read as "the game continues".
	if spectator && sess.Room != nil && sess.Room.Cancelled {
		return p
	}
	if spectator {
		// The spectator projection is the public table with no hand at all — not
		// even in an open-hands room — unless the host has allowed spectator hands
		// and a seat was named. Then it is that player's board, with no legal
		// actions, because a spectator cannot act (D-45).
		allowed := sess.Room != nil && sess.Room.WatchHands
		players := len(sess.Game.Players)
		if allowed && as >= 0 && as < players {
			p.State = engine.SnapshotFor(sess.Game, engine.View{Seat: as, OpenHands: false})
			// Empty slice, not nil: the wire contract uses [] so the client never
			// has to null-guard.
			p.State.Legal = []engine.ActionView{}
			p.WatchingAs = as
		} else {
			p.State = engine.SnapshotFor(sess.Game, engine.View{Seat: -1, OpenHands: false})
		}
	} else {
		openHands := sess.Pending != nil && sess.Pending.OpenHands
		p.State = engine.SnapshotFor(sess.Game, engine.View{Seat: seat, OpenHands: openHands})
	}
	p.HasGame = true
	// A co-op table never publishes its seed while it is being played: in a room a
	// known seed fixes the shuffle and therefore every hand, so it is a full
	// hidden-information break (F-2). Solo keeps its practice seed; the table gets
	// it back when the game ends, which is when it stops being a secret.
	if len(p.State.Players) > 1 && sess.Game.Phase != engine.Won && sess.Game.Phase != engine.Lost {
		p.State.Seed = ""
		p.State.SeedVisible = false
	}
	// Names come from the projection's snapshot, not from a second read of the book.
	for i := range p.State.Players {
		p.State.Players[i].Name = names[p.State.Players[i].Seat]
	}
	return p
}

// lobbyFacts answers the one question the DELETE path asks — the room's code and
// whether it has been dealt to — in one lock. It used to read the code first and the
// lobby flag second, which is two lock round trips for one fact.
//
// A rematch lobby has been dealt to: it keeps its seats, the finished game and the log, so
// DELETE must cancel it rather than destroy it, exactly as it does for a live or finished
// table (D-102 item 4). Lobby alone would say otherwise if the rematch state were ever
// written into that flag, which is why both are asked here.
func (s *Store) lobbyFacts(sess *Session) (code string, lobby bool, started bool) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.Room == nil {
		return "", false, false
	}
	return sess.Room.Code, sess.Room.Lobby, !sess.Room.Lobby || sess.Room.Rematch
}

// roomFacts reads the room's code and host seat under the session lock.
func (s *Store) roomFacts(sess *Session) (code string, hostSeat int, ok bool) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.Room == nil {
		return "", 0, false
	}
	return sess.Room.Code, sess.Room.HostSeat, true
}

// ProjectFor takes and releases the session lock itself and returns a projection that
// shares nothing mutable with the session: every slice in the state is rebuilt. The
// room view's Themes field is the shared coopThemeOrder slice, which is read-only, so
// it is not copied per frame.
// This is the only projection a seat route may use.
func (s *Store) ProjectFor(sess *Session, seat int) Projection {
	now := s.now()
	sess.mu.Lock()
	p := s.projectLocked(sess, seat, false, -1, now)
	sess.mu.Unlock()
	return p
}

// ProjectForWatcher authenticates the watch id and projects in the same critical
// section, so a watch id cannot be revoked between the check and the read.
func (s *Store) ProjectForWatcher(sess *Session, id string, as int) (Projection, bool) {
	now := s.now()
	sess.mu.Lock()
	ok := s.watcherAuthLocked(sess, id)
	var p Projection
	if ok {
		s.touchWatcherLocked(sess, id, now)
		p = s.projectLocked(sess, -1, true, as, now)
	}
	sess.mu.Unlock()
	return p, ok
}

// ViewFor is the seat projection in the older tuple shape, kept so callers that only
// need the state do not have to know about Projection.
func (s *Store) ViewFor(sess *Session, seat int) (int, engine.ClientState, bool) {
	p := s.ProjectFor(sess, seat)
	return p.Seq, p.State, p.HasGame
}

// ViewForWatcher is the spectator projection in the older tuple shape. It does not
// authenticate a watch id; use ProjectForWatcher when there is one.
func (s *Store) ViewForWatcher(sess *Session, as int) (int, engine.ClientState, bool, int) {
	now := s.now()
	sess.mu.Lock()
	p := s.projectLocked(sess, -1, true, as, now)
	sess.mu.Unlock()
	return p.Seq, p.State, p.HasGame, p.WatchingAs
}

// Seat policies for an absent player (D-41). The table waits; it never plays for
// someone, and it never shrinks itself by a seat.
const (
	// awayAfter is when a seat is shown as away: a few missed heartbeats.
	awayAfter = 90 * time.Second
	// takeAfter is when the host may hand that seat to a new device.
	takeAfter = 5 * time.Minute
	// rejoinTTL is how long a reconnect link the host shared stays usable.
	rejoinTTL = 10 * time.Minute
)

// touchAt stamps a seat's last-seen time with the caller's clock. Caller holds sess.mu.
// ApplyFor repeats this loop for the acting seat, so it lives here once.
func (s *Store) touchAt(sess *Session, seat int, now time.Time) {
	// A solo session has no room: the lesson bot drives the same apply path, and a nil Room here
	// crashed the server the first time it was asked to play a solo seat.
	if sess.Room == nil {
		return
	}
	for i := range sess.Room.Seats {
		if sess.Room.Seats[i].Seat == seat {
			sess.Room.Seats[i].LastSeen = now
		}
	}
}

// touch stamps a seat as alive now; the caller holds the session lock.
func (s *Store) touch(sess *Session, seat int) {
	s.touchAt(sess, seat, s.now())
}

// TouchSeat records that a seat's client is alive. A poll or a stream heartbeat is
// the signal, not tab visibility: a player watching the board is present even if
// the browser window is in the background.
func (s *Store) TouchSeat(sess *Session, seat int) {
	sess.mu.Lock()
	if sess.Room == nil {
		sess.mu.Unlock()
		return
	}
	s.touch(sess, seat)
	now := s.now()
	sess.UpdatedAt = now
	// A human touch on a bot seat is the owner coming back: stop playing for them.
	reclaimed := false
	if i := seatIndexLocked(sess, seat); i >= 0 && sess.Room.Seats[i].Bot {
		sess.Room.Seats[i].Bot = false
		sess.Room.Seats[i].Left = false
		reclaimed = true
		sess.Seq++
		s.enqueuePersistLocked(sess)
	}
	start, stop, done := reconcileBotsLocked(sess)
	// Someone is here, and this is the cheapest place to notice that the host is not.
	s.electHostLocked(sess, now)
	sess.mu.Unlock()
	goStartBot(s, sess, start, stop, done)
	if reclaimed {
		s.Publish(sess, "bot")
	}
	if s.sweepBotFill(sess) {
		s.Publish(sess, "botfill")
	}
}

// Cancel ends the table for everyone. The room file stays until the GC so the other
// seats can read the reason instead of seeing the room vanish mid-turn.
func (s *Store) Cancel(sess *Session, hostSeat int) (err error) {
	// The answer is the cancelled board: a crash before the snapshot landed would
	// bring the table back live and let somebody join it. Enqueue under the lock,
	// wait after the deferred unlock.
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
	if hostSeat != sess.Room.HostSeat {
		return ErrNotHost
	}
	sess.Room.Cancelled = true
	sess.Room.Lobby = false
	// Cancelled dominates the rematch state: every route that asks either question refuses a
	// cancelled table, so a rematch lobby the host closes cannot be dealt from or replayed.
	sess.Seq++
	sess.UpdatedAt = s.now()
	wait = s.persistConfirmedLocked(sess)
	return nil
}

// Start deals the game. Every seat must be ready and at least two seats must be
// taken; after that the lobby is closed and the seats are fixed.
//
// It is the ONLY place that deals. A rematch lobby is dealt from here too, which is what
// keeps the finished game's log and result downloadable until the next deal: the rotation
// happens when the new game begins, not when the host asks for one (D-102 item 3).
func (s *Store) Start(sess *Session, seat int, expectedSeq int) error {
	sess.mu.Lock()
	if expectedSeq >= 0 && expectedSeq != sess.Seq {
		sess.mu.Unlock()
		return ErrStaleSeq
	}
	if sess.Room == nil {
		sess.mu.Unlock()
		return ErrNoRoom
	}
	// A rematch lobby is dealt from like a fresh one. Anything else that has been dealt
	// -- a live game, a finished one nobody asked to replay -- still refuses.
	if !sess.Room.Lobby && !sess.Room.Rematch {
		sess.mu.Unlock()
		return ErrRoomStarted
	}
	// A cancelled table is not dealable, including a rematch lobby the host has just
	// closed: Cancel leaves Rematch set, and only this check stands between the two.
	if sess.Room.Cancelled {
		sess.mu.Unlock()
		return ErrCancelled
	}
	if seat != sess.Room.HostSeat {
		sess.mu.Unlock()
		return ErrNotHost
	}
	now := s.now()
	if len(sess.Room.Seats) < 2 {
		sess.mu.Unlock()
		return ErrNotReady
	}
	if len(sess.Room.Seats) > roomCapacity {
		sess.mu.Unlock()
		return ErrNotReady // unreachable: joins are capped
	}
	for _, rs := range sess.Room.Seats {
		if !rs.Ready {
			sess.mu.Unlock()
			return ErrNotReady
		}
	}
	if sess.Pending == nil {
		sess.mu.Unlock()
		return ErrNotReady
	}

	// A rematch starts a new run over the same seats: the finished game's log takes its
	// numbered name now, so everything the result sheet offers was still there while the
	// table waited (D-47), and the lobby flag that made this room a waiting room goes. The
	// rotation travels with the log reset below, so both run on the writer, not under the lock.
	rotate := sess.Room.Rematch
	if rotate {
		sess.Room.Rematch = false
	}

	seed := sess.Pending.Seed
	seedRandom := seed == ""
	if seedRandom {
		seed = engine.RandomSeed()
	}
	sess.Game = engine.NewGame(engine.SetupOptions{
		Seed:       seed,
		SeedRandom: seedRandom,
		Theme:      sess.Pending.Theme,
		Jokers:     dealJokers(sess.Pending.Theme, sess.Pending.Jokers, sess.Pending.JokersCustom, seed),
		Rules:      sess.Pending.Rules,
		NumPlayers: len(sess.Room.Seats),
	}, engine.NewSeededRand(seed))
	sess.Room.Lobby = false
	sess.revealUntil = time.Time{}
	// A new log starts clean: degraded described the log that just rotated, and carrying
	// the flag forward would warn the host about a replay that is complete (F-8).
	sess.degraded = false
	// The first deal of a table is a run like any other: without an id it cannot be recorded
	// exactly once, and a replayed request would count the same game twice. The counter has its own
	// leaf mutex (runMu), because this code already holds the session lock and the store lock is
	// taken in store -> session order by GC.
	s.runMu.Lock()
	s.runCounter++
	sess.RunID = s.runCounter
	s.runMu.Unlock()
	sess.Counted = false
	start, stop, done := reconcileBotsLocked(sess)
	sess.Seq++
	sess.UpdatedAt = now
	sess.cache = map[string]cachedAction{}
	s.startReplayLocked(sess, rotate)
	// The deal is the board every seat acts on next, so the snapshot is a confirmed
	// write: queued under the lock, waited for after releasing it.
	wait := s.persistConfirmedLocked(sess)
	sess.mu.Unlock()
	goStartBot(s, sess, start, stop, done)
	return wait.wait()
}

// PlayAgain puts the table that just finished back into a waiting room: the same code,
// the same seats, tokens and names, the same finished game on screen (D-102). It deals
// nothing — Start does — so the result and the log stay readable and downloadable while
// the players decide, and the next deal is a new run with a new random seed.
func (s *Store) PlayAgain(sess *Session, hostSeat, expectedSeq int) (err error) {
	// The rematch lobby is the headline state players see after this answer, and the
	// next Start checks the sequence it carries. A restart before the snapshot landed
	// would restore the finished table; the write is confirmed (T1.3's restart proof).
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
	if sess.Room.Cancelled {
		return ErrCancelled
	}
	if hostSeat != sess.Room.HostSeat {
		return ErrNotHost
	}
	if sess.Room.Lobby {
		return ErrRoomStarted // there is no finished game to replay
	}
	// Only a finished game may be replayed. Without this one POST /again during a live
	// game put the table into a rematch lobby under three players.
	if sess.Game.Phase != engine.Won && sess.Game.Phase != engine.Lost {
		return ErrRoomStarted
	}
	if expectedSeq >= 0 && expectedSeq != sess.Seq {
		return ErrStaleSeq
	}
	if sess.Pending == nil {
		return ErrNotReady
	}
	if sess.Room.Rematch {
		return ErrRoomStarted // already waiting for the next deal; /again is not a queue
	}
	now := s.now()
	sess.Room.Rematch = true
	// Left and Kicked described the game that just ended. A seat that still has a token has
	// an owner to bring back, so it is at the table again; a seat whose token was cleared
	// (leave and kick both clear it) has nobody to bring back and stays the chair it is —
	// a bot's, if a bot took it. Ready is deliberately NOT touched: the shipped client has
	// no ready control, so clearing it would build a lobby that can never start.
	for i := range sess.Room.Seats {
		rs := &sess.Room.Seats[i]
		if rs.TokenHash == "" {
			continue
		}
		rs.Left = false
		rs.Kicked = false
	}
	// A rematch always deals a fresh game. A named seed is a fixture for tests and lessons,
	// and re-dealing the identical game is not a rematch: clearing it here makes Start draw
	// a random one (D-102 item 2).
	sess.Pending.Seed = ""
	// The reveal gate belonged to the last action of the finished game; a waiting room has
	// no screen for it to hold.
	sess.revealUntil = time.Time{}
	// The crown follows the table, not the seat number: if the host that finished the game is
	// not present any more, the waiting room must not be held by a chair nobody is sitting in.
	// /again does not stamp the caller's presence (unlike a poll or an action), so a host that
	// has been silent past takeAfter hands the crown on, exactly as the stream tick would.
	// The sequence advances exactly once: the seats, the seed to be drawn and the crown
	// are different from what the client last saw, and /start checks expectedSeq against
	// this. A crown move already bumped it, and a second bump here would make live.js
	// read a two-step jump as a lost frame and repair for nothing.
	if !s.electHostLocked(sess, now) {
		sess.Seq++
	}
	sess.UpdatedAt = now
	wait = s.persistConfirmedLocked(sess)
	return nil
}

// ViewFor returns a seat's projection: its own hand, the seat rail, and legal
// actions only when it may act.
// ok is false while the room is still a lobby: there is no game to project yet.
// ApplyFor runs an action for a seat. It is the only writer of room state, and it
// holds the lock across the turn gate and the engine call so a second request
// cannot slip between them. Seat authorisation lives here, not in the engine
// (R-056).
func (s *Store) ApplyFor(sess *Session, seat int, actionID string, expectedSeq int, act engine.Action) (int, []engine.Event, []byte, error) {
	sess.mu.Lock()
	seq, events, body, records, wait, err := s.applyForLocked(sess, seat, actionID, expectedSeq, act, true)
	sess.mu.Unlock()
	// The answer hands the acting seat the board it acts on next, so the snapshot is a confirmed
	// write: enqueued under the lock above, waited for here with it released (D-99). A failed wait
	// is propagated, so the handler answers without a board instead of promising one it could not
	// make durable. Only a landed write marks the cached id safe to replay; a retry before that
	// gets a retryable error, never the body of an unlanded move.
	if err == nil && wait != nil {
		err = wait.wait()
		if actionID != "" {
			if err == nil {
				confirmCachedAction(sess, seatKey(seat, actionID), seq, wait)
			} else {
				failCachedAction(sess, seatKey(seat, actionID), seq, wait, err)
			}
		}
	}
	// The account writes happen outside the session lock: RecordStats rewrites accounts.json with an
	// fsync, and a table must not wait on the disk to see its own move.
	s.recordStats(sess, records)
	if err != nil {
		return seq, nil, nil, err
	}
	return seq, events, body, nil
}

// applyForBot is ApplyFor for a bot's own step, with the loop's identity as a second gate. expectedSeq
// alone cannot refuse a step that took its projection *after* a hand-over, a re-deal or a delete: those
// mutations bump the sequence, so the fresh projection carries the new one and matches.
//
// The identity is the pair the loop was armed with: its stop channel, and the epoch at the arm. The stop
// channel catches a retired or superseded arm (StopSoloBot nils botStop; a new arm replaces it). The epoch
// catches the gap between a mutation and that stop, where the arm is still current but the game is not.
// Both are compared here, under the lock the write happens under, so a step cannot outrun either.
func (s *Store) applyForBot(sess *Session, seat int, expectedSeq int, stop chan struct{}, act engine.Action) (int, []engine.Event, []byte, error) {
	sess.mu.Lock()
	if sess.deleted || stop == nil || sess.botStop != stop || sess.botArmEpoch != sess.botEpoch {
		seq := sess.Seq
		sess.mu.Unlock()
		return seq, nil, nil, ErrStaleSeq
	}
	seq, events, body, records, _, err := s.applyForLocked(sess, seat, "", expectedSeq, act, false)
	sess.mu.Unlock()
	// The account writes happen outside the session lock, exactly as ApplyFor does them.
	s.recordStats(sess, records)
	return seq, events, body, err
}

// applyForLocked is ApplyFor with the session lock held. It returns the stat records to write after the
// lock is released, and the wait for its snapshot when confirmed: a human action's answer carries the
// board the client acts on next, so it waits for that snapshot outside the lock, while a bot's step
// answers nobody and stays queued.
func (s *Store) applyForLocked(sess *Session, seat int, actionID string, expectedSeq int, act engine.Action, confirmed bool) (int, []engine.Event, []byte, []statRecord, *writeWait, error) {
	// The gates come before the cache: a retry must be refused for the reason the
	// room is refusing now, not handed the answer it got before the host cancelled it.
	// An idempotent answer that survives its round is a way to act on a dead table
	// (F-10).
	if sess.Room != nil && sess.Room.Cancelled {
		return sess.Seq, nil, nil, nil, nil, ErrCancelled
	}
	// A rematch lobby shows the finished game, so there is a board on screen but no game to
	// act in: the room refuses, which is a different answer from the engine's "the game is
	// over" (D-102). A lobby that was never dealt refuses here too.
	if sess.Room != nil && (sess.Room.Lobby || sess.Room.Rematch) {
		return sess.Seq, nil, nil, nil, nil, ErrRoomStarted
	}
	key := ""
	if actionID != "" {
		key = seatKey(seat, actionID)
		if cached, ok := sess.cache[key]; ok {
			// The cache answers before the turn and sequence gates, so this is the only
			// thing between an unlanded write and a 200 with a board.
			if cached.write != nil && !cached.confirmed {
				if cached.writeErr != nil {
					return cached.seq, nil, nil, nil, nil, errActionSaveFailed
				}
				return cached.seq, nil, nil, nil, nil, errUnconfirmedAction
			}
			return cached.seq, cached.events, cached.body, nil, nil, nil
		}
	}
	actor := sess.Game.ActiveSeat
	if sess.Game.SeatChoice != nil {
		actor = sess.Game.SeatChoice.By
	}
	if seat != actor {
		return sess.Seq, nil, nil, nil, nil, ErrNotYourTurn
	}
	if expectedSeq >= 0 && expectedSeq != sess.Seq {
		return sess.Seq, nil, nil, nil, nil, ErrStaleSeq
	}

	rng := engine.NewRandAt(sess.Game.Seed, sess.Game.RGNDraws)
	next, events, err := engine.Transition(sess.Game, act, rng)
	if err != nil {
		return sess.Seq, nil, nil, nil, nil, err
	}
	sess.Game = next
	sess.Seq++
	sess.UpdatedAt = s.now()
	s.touchAt(sess, seat, sess.UpdatedAt)
	records := s.recordFinishedRun(sess, next)
	// Hold the bots for as long as this action's reveal plays. Every actor stamps it:
	// a human play is news to the other seats exactly as a bot's play is.
	//
	// It EXTENDS the current deadline, never shortens it. Humans are not gated, so the
	// seat that just queued four panels can immediately take a zero-panel action (a
	// yield, an end-payment, a Jester flip); clearing the deadline there let a bot act on
	// top of panels the table had not finished. A shorter action cannot cancel an earlier,
	// longer reveal.
	sess.revealUntil = extendReveal(sess.revealUntil, sess.UpdatedAt, revealBudget(events, len(next.Players) == 1))

	body, err := actionBody(sess.Seq, events)
	if err != nil {
		// The run is already marked counted and the records are already decided: returning nil here
		// would lose a finished game for good, because a retry cannot regenerate it.
		return sess.Seq, nil, nil, records, nil, err
	}
	// The step is queued before the snapshot, deliberately. 1.1.1 ordered it the other way
	// ("a log line must never outlive the snapshot it belongs to"), which left the worse
	// failure: the confirmed snapshot lands, the answer is released, and a crash before the
	// step write loses one step of the record while the board is current. The queue is FIFO
	// under sess.mu, so step-first means a confirmed snapshot implies the step is on disk.
	// The cost is the other direction: if the snapshot write fails after the step landed, the
	// log is one step ahead of the session file. The table then recovers from the log, which
	// is the authoritative record, and the session is marked degraded either way.
	s.enqueueStepLocked(sess, seat, act, sess.Game)
	var wait *writeWait
	if confirmed {
		wait = s.persistConfirmedLocked(sess)
	} else {
		s.enqueuePersistLocked(sess)
	}
	// The id remembers its write, not just its body. ApplyFor marks it confirmed
	// only after the wait above succeeds; a failed wait leaves a replay retryable.
	if key != "" {
		sess.remember(key, cachedAction{seq: sess.Seq, events: events, body: body, write: wait})
	}
	return sess.Seq, events, body, records, wait, nil
}

// seatKey scopes an action id to its seat: two clients may pick the same id, and a
// retry must only ever return its own cached answer.
func seatKey(seat int, actionID string) string {
	return strconv.Itoa(seat) + ":" + actionID
}

// RoomListing is one row of the join screen.
type RoomListing struct {
	Code     string `json:"code"`
	Seats    int    `json:"seats"`
	Capacity int    `json:"capacity"`
	Lobby    bool   `json:"lobby"`
	Theme    string `json:"theme"`
	// Phase reads "lobby" until the deal, because a table that has not started has
	// no turn to be in.
	Phase     string    `json:"phase"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Rooms lists rooms for the join screen.
func (s *Store) Rooms() []RoomListing {
	sessions := s.sessionList()

	out := make([]RoomListing, 0, len(sessions))
	now := s.now()
	for _, sess := range sessions {
		sess.mu.Lock()
		// A finished table is no longer a table to join or watch, a room waiting for a rematch
		// is a finished table, and a room with no write for an hour is abandoned: none belongs
		// on the front page. The rematch term is explicit because a rematch lobby looks joinable
		// — it has a seat book and it is not cancelled — while nobody may take a new chair in it.
		rematch := sess.Room != nil && sess.Room.Rematch
		finished := sess.Room != nil && !sess.Room.Lobby && (sess.Game.Phase == engine.Won || sess.Game.Phase == engine.Lost)
		stale := now.Sub(sess.UpdatedAt) > roomIdleTTL
		if sess.Room != nil && !sess.Room.Cancelled && !rematch && !finished && !stale {
			entry := RoomListing{
				Code:      sess.Room.Code,
				Seats:     len(sess.Room.Seats),
				Capacity:  roomCapacity,
				Lobby:     sess.Room.Lobby,
				Phase:     "lobby",
				UpdatedAt: sess.UpdatedAt,
			}
			if !sess.Room.Lobby {
				entry.Phase = sess.Game.Phase.String()
			}
			if sess.Pending != nil {
				entry.Theme = sess.Pending.Theme
			}
			out = append(out, entry)
		}
		sess.mu.Unlock()
	}
	return out
}

// ByCode finds a room session by its code.
func (s *Store) ByCode(code string) (*Session, bool) {
	code = strings.ToUpper(strings.TrimSpace(code))
	s.mu.RLock()
	id := s.roomIndex[code]
	s.mu.RUnlock()
	if id == "" {
		return nil, false
	}
	sess, ok := s.Get(id)
	if !ok {
		return nil, false
	}
	// A room past the idle hour is gone even if the once-a-minute GC has not reached
	// the file yet: the front page already hides it, and a rejoin must not race the
	// sweep.
	sess.mu.Lock()
	stale := sess.Room != nil && s.now().Sub(sess.UpdatedAt) > roomIdleTTL
	sess.mu.Unlock()
	if stale {
		return nil, false
	}
	return sess, true
}

// Now exposes the store clock so the API layer can age seats consistently (and so
// tests can move it).
func (s *Store) Now() time.Time { return s.now() }
