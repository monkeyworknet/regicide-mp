package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"regicide/engine"
)

// Session is one player's game. The engine state is authoritative; Seq guards
// against out-of-order requests and ActionCache makes retries idempotent.
type Session struct {
	ID        string      `json:"id"`
	Seq       int         `json:"seq"`
	Game      engine.Game `json:"game"`
	CreatedAt time.Time   `json:"createdAt"`
	UpdatedAt time.Time   `json:"updatedAt"`
	Claimed   bool        `json:"claimed"`
	// AccountSub binds this session to a signed-in account at creation (ADR-016).
	// Empty for guest sessions; never adopted mid-run.
	AccountSub  string `json:"accountSub,omitempty"`
	AccountName string `json:"accountName,omitempty"`
	// Counted marks that this session's result has been recorded against the account.
	Counted bool `json:"counted,omitempty"`
	// RunID identifies this deal for idempotent recording.
	RunID int64 `json:"runId,omitempty"`
	// Tutorial is the lesson id this session plays, or empty for an ordinary game. It is
	// persisted, so a reload, a restart and the end sheet all agree — and so a restart
	// re-deals the lesson instead of quietly turning it into a practice run.
	Tutorial string `json:"tutorial,omitempty"`
	// Opening is the authored board a lesson deals. It is persisted with the session so a reload keeps the
	// replay header honest: without it a re-read lesson session would record a replay that rebuilds the
	// seeded deal instead of the board the player actually played (F8).
	Opening *engine.Opening `json:"opening,omitempty"`
	// LessonStep is how many lesson steps this session has matched, and LessonLeft says the
	// player played something else. They live here rather than in the browser so a reload, a
	// second tab and a restart all agree with the board.
	LessonStep int  `json:"lessonStep,omitempty"`
	LessonLeft bool `json:"lessonLeft,omitempty"`
	// Room is set for a co-op session and nil for a solo one. Pending remembers how
	// the lobby was configured until the game is dealt.
	Room    *RoomInfo    `json:"room,omitempty"`
	Pending *pendingGame `json:"pending,omitempty"`

	// watchers are spectators: ephemeral, in memory only, never persisted.
	watchers map[string]*Watcher

	// hub is this room's set of live streams, in memory only: a restart is a
	// reconnect, not a session.
	hub *hub

	// outq carries this session's disk writes, in apply order, to a single goroutine
	// so no file write ever happens under mu (F-29).
	outq       chan writeJob
	writerDone chan struct{}
	// replayTickets are the host's short-lived grants for the browser viewer. In
	// memory only: a ticket that survives a restart is not short-lived.
	replayTickets map[string]time.Time

	// games counts the deals this session has had, so an old log can be kept under a
	// numbered name instead of being overwritten (PlayAgain).
	games int

	// degraded is set when the log has fallen behind and the replay is no longer
	// the whole game (F-8). The room view reports it.
	degraded bool
	// The saved-state flag is ordered by ENQUEUE SEQUENCE, not by a drop count, because a
	// count can double-count: the writer bumps the loss count when a write fails, which is
	// after that job captured its own enqueue state, so a newer snapshot landing could leave
	// a current file reported as behind.
	//
	// snapNext is the sequence to hand the next enqueued snapshot (starts at 1, so a landed
	// write can always advance past the zero value). snapLanded is the highest sequence whose
	// write actually landed; snapLost is the highest sequence that was actually lost. The
	// saved state is behind when snapLanded < snapLost - a snapshot that is merely queued is
	// not a loss, and losing an older snapshot stops mattering once a newer one lands.
	// Sequences rather than a bool because a drop and a landing race: a slow writer finishing
	// an older snapshot must not clear a loss that came after it (T2.4).
	snapNext   int64
	snapLanded int64
	snapLost   int64
	// snapshotDrops and snapshotLanded are the pre-1.1.2 counters. They no longer decide
	// anything in production - stateBehindLocked reads snapLanded/snapLost above - and are
	// kept only because tests observe them. If you are re-deriving the invariant, read the
	// three fields above, not these two. gap (writeJob) is the matching legacy capture.
	snapshotDrops  int64
	snapshotLanded int64
	// writing is set while the writer goroutine is inside a job, so GC can tell a
	// quiet queue from a quiet disk.
	writing bool
	// botStop closes when no seat is held by a bot any more. botRunning says the
	// single bot goroutine is alive, so reconciling the seat book never starts a
	// second one.
	botStop chan struct{}
	// botDone closes when the loop returns. StopBots waits on it: closing botStop asks the loop to
	// leave, it does not mean it has left, and a bot caught mid-step keeps writing to the log.
	botDone    chan struct{}
	botRunning bool
	// deleted marks a session being removed, so a /bot start that lands mid-delete cannot arm a loop on it.
	deleted bool
	// botEpoch invalidates a /bot start that raced a hand-over, a re-deal or a delete: the start reads the
	// epoch, the mutation bumps it, and StartSoloBot refuses an epoch that has moved.
	botEpoch int64
	// botArmEpoch is the epoch the running loop was armed at. A step compares it with botEpoch under the
	// lock the write takes, which is what refuses a write from a loop whose game was taken back between the
	// mutation and the stop -- a case the stop signal cannot catch, because the signal has not been sent yet
	// (A7).
	botArmEpoch int64
	// revealUntil is when the table's reveal for the last action has finished on the
	// screen. No bot acts before it: the player is still reading the last move
	// (0.9.8). It is in-memory only, like botStop; a restart is a fresh table.
	revealUntil time.Time

	mu    sync.Mutex
	cache map[string]cachedAction
}

type cachedAction struct {
	seq    int
	events []engine.Event
	body   []byte
	// write is the confirmed snapshot that makes this answer safe to replay with a
	// board. Nil for cache entries whose answer does not carry that snapshot (the
	// lesson-step cache reads the whole session on replay).
	write *writeWait
	// confirmed is set only after wait() on write succeeded, under sess.mu. A retry
	// that arrives before then must not be told the move is durable.
	confirmed bool
	// writeErr is set when the first attempt's wait failed: this id can never confirm, so a
	// retry must be told that instead of being invited to retry forever.
	writeErr error
}

// errUnconfirmedAction is the retryable answer to a cached action whose snapshot has
// not landed. It carries no board: the first attempt may still be waiting, or its
// write may have failed or timed out, and a retry must not inherit its body.
var errUnconfirmedAction = fmt.Errorf("%w: cached action snapshot did not land", errWriteWaitTimeout)

// errActionSaveFailed answers a retry of an action id whose own save already failed. Unlike
// errUnconfirmedAction this is not an invitation to retry: the id can never confirm.
var errActionSaveFailed = errors.New("that action id can never confirm; re-read the board")

// confirmCachedAction records the outcome of a confirmed action's wait on its cache
// entry. The id and sequence must still match the entry this wait belongs to: a
// re-deal empties the cache, and a later action can reuse neither the seq nor the id.
// Caller holds no session lock.
func confirmCachedAction(sess *Session, key string, seq int, wait *writeWait) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if cached, ok := sess.cache[key]; ok && cached.seq == seq && cached.write == wait {
		cached.confirmed = true
		sess.cache[key] = cached
	}
}

// failCachedAction records that the wait on a confirmed action failed, so a retry of this id
// is answered as futile rather than as in-flight. Same guards as confirmCachedAction.
func failCachedAction(sess *Session, key string, seq int, wait *writeWait, cause error) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if cached, ok := sess.cache[key]; ok && cached.seq == seq && cached.write == wait {
		cached.writeErr = cause
		sess.cache[key] = cached
	}
}

// maxCachedActions bounds the per-session idempotency cache. Action ids are
// client-supplied, so an unhelpful client could otherwise grow the map without
// limit. Older entries are dropped first; a retry of a very old id simply runs
// again, which the sequence check still rejects if it is stale.
const maxCachedActions = 64

// defaultDrainTimeout bounds a writer drain and, with it, a confirmed caller's wait.
// Ten seconds is the server's shutdown budget: a write that cannot land in that time
// is reported as failed rather than waited on forever.
const defaultDrainTimeout = 10 * time.Second

// setTutorial records the lesson a session plays. Called once, at creation.
//
// It takes and releases sess.mu itself, so a caller must NOT already hold it: the queued
// write needs the lock, and the pair would deadlock. Everything that writes a session
// follows the same shape: mutate under mu, unlock, and let the queue do the disk (D-99).
func (s *Store) setTutorial(sess *Session, id string) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	sess.Tutorial = id
	sess.LessonStep = 0
	sess.LessonLeft = false
	s.enqueuePersistLocked(sess)
}

// lessonState reads the lesson id and its progress in one lock.
func (s *Store) lessonState(sess *Session) (id string, step int, left bool) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.Tutorial, sess.LessonStep, sess.LessonLeft
}

// setLessonState replaces the lesson progress and persists it. Pass step 0 and left false to
// restart a lesson.
// HandOverLesson detaches the script in one locked mutation: the epoch moves (so a /bot start that read
// the old epoch is refused), the sequence moves (so an action computed before it is stale), and the
// lesson goes. The caller stops any armed loop AFTER this returns -- an arm that slipped in before the
// stop is stopped by it, and an arm after it is refused because there is no lesson left.
func (s *Store) HandOverLesson(sess *Session) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	sess.botEpoch++
	sess.Seq++
	sess.UpdatedAt = s.now()
	sess.Tutorial = ""
	sess.LessonStep = 0
	sess.LessonLeft = false
	s.enqueuePersistLocked(sess)
}

// setLessonState replaces the lesson progress and persists it. Pass step 0 and left false to restart a
// lesson.
func (s *Store) setLessonState(sess *Session, step int, left bool) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	sess.LessonStep = step
	sess.LessonLeft = left
	// Through the session's queue, not a direct file write: an action has already queued its
	// own snapshot, and a second, unordered write raced it — the review reproduced a stale
	// lessonStep landing 20 ms after the action's. One FIFO keeps progress with the move.
	s.enqueuePersistLocked(sess)
}

// tutorialOf reads the lesson id for a session.
func (s *Store) tutorialOf(sess *Session) string {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.Tutorial
}

// sessionList snapshots the store's sessions under the read lock. Four paths (room
// listing, shutdown, ticket lookup, write flush) each walked the map by hand with the
// same three lines; the snapshot is what lets them work without the store lock.
func (s *Store) sessionList() []*Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := make([]*Session, 0, len(s.sess))
	for _, sess := range s.sess {
		list = append(list, sess)
	}
	return list
}

// actionBody is the answer one applied action returns: the sequence and the events it
// produced. Apply and ApplyFor built the same struct with the same tags by hand.
func actionBody(seq int, events []engine.Event) ([]byte, error) {
	return json.Marshal(struct {
		Seq    int            `json:"seq"`
		Events []engine.Event `json:"events"`
	}{Seq: seq, Events: events})
}

// remember stores one idempotency entry, evicting the oldest when full.
func (sess *Session) remember(id string, c cachedAction) {
	if sess.cache == nil {
		sess.cache = map[string]cachedAction{}
	}
	if _, exists := sess.cache[id]; !exists && len(sess.cache) >= maxCachedActions {
		oldestID, oldestSeq := "", 0
		first := true
		for k, v := range sess.cache {
			if first || v.seq < oldestSeq {
				oldestID, oldestSeq, first = k, v.seq, false
			}
		}
		if oldestID != "" {
			delete(sess.cache, oldestID)
		}
	}
	sess.cache[id] = c
}

// Store owns sessions and the leaderboard, with atomic JSON persistence.
type Store struct {
	dir  string
	now  func() time.Time
	mu   sync.RWMutex
	sess map[string]*Session
	// roomIndex maps a room code to its session id. It is rebuilt from disk at
	// startup so a restart does not forget the rooms people are sitting in.
	roomIndex map[string]string

	boardMu sync.Mutex
	board   Leaderboard

	auth *Auth

	limits *rateLimiter
	// seatLimits is the per-seat action budget. The IP limiter bounds a host; this
	// bounds one seat's client, so a loop in one tab cannot spend another player's
	// turns or drown the hub.
	seatLimits *rateLimiter
	// cursorLimits bounds pointer frames only: sharing the IP bucket made the client's
	// own 30 Hz rate exceed it, so most dots were dropped as 429s.
	cursorLimits *rateLimiter
	// runMu guards runCounter alone. The counter is bumped by code paths that already hold the
	// session lock, and GC takes the store lock before a session lock (store -> session). Taking
	// s.mu from inside sess.mu therefore inverted the documented order and could deadlock against a
	// sweep, so the counter gets a leaf mutex that is never held while acquiring anything else.
	runMu      sync.Mutex
	runCounter int64
	// gcHook runs inside GC between the idle check and the write drain, with the store
	// lock held and the session lock free. Only a test sets it: it is how the
	// delete-after-drain race is made deterministic.
	gcHook func(*Session)
	// botPace is how long a bot waits between actions. It is a field so a test can move
	// the clock without sleeping through a real table's rhythm.
	botPace time.Duration
	// botFill is how long a silent seat waits before a bot takes its chair. It is a
	// field for the same reason as botPace: a browser check must not sit through the
	// real minute. The shipped value is botFillAfter.
	botFill time.Duration
	// logf is where queue failures are reported. A nil logf stays silent, which is
	// what tests want.
	logf func(format string, args ...any)
	// writeHook, when set, is called for every job the writer attempts (tests only).
	writeHook func(sess *Session, job writeJob)
	// writeFailHook, when set and it returns an error, makes that attempt fail without
	// touching the disk. Test seam for the lost-snapshot path; nil in production.
	writeFailHook func(sess *Session, job writeJob) error
	// beforeDoneHook runs in the writer immediately before a job's confirmed waiter is
	// released (tests only). The landing record must already be in place at this point:
	// an answer built from the wait reads it, so the ordering is a promise. A test cannot
	// observe it by reading after wait() -- it would race the writer for sess.mu and
	// mostly lose -- so it reads here instead.
	beforeDoneHook func(sess *Session, job writeJob)
	// writeFile is how a session snapshot reaches the disk. A field so a test can hold
	// a write in flight and prove the table is still served while it hangs (D-99);
	// production is writeFileAtomic.
	writeFile func(path string, data []byte) error
	// drainTimeout bounds how long Delete or FlushWrites waits for a writer before
	// leaving its files to the next sweep. A test sets it short to prove the bound.
	drainTimeout time.Duration
	// drainWaitHook runs in drainWrites right after closing the queue and before waiting
	// for the writer to finish (tests only).
	drainWaitHook func(*Session)
	// tombstones are the ids of sessions that have been deleted: a queued write for one
	// must never reach the disk, even if its writer starts after the files were
	// removed. tombRing bounds the set to the last maxTombstones ids; tombMu is a leaf
	// lock, taken under sess.mu by the enqueue paths and never the other way round.
	tombMu     sync.Mutex
	tombstones map[string]struct{}
	tombRing   []string
	tombNext   int
	// pendingStats holds finished runs whose account write failed. Guarded by its own leaf mutex: the
	// action path reaches it after releasing the session lock, and nothing inside it takes another lock.
	statsMu      sync.Mutex
	pendingStats []pendingStat
	// projectHook runs inside projectLocked after the room view is built and before the
	// board's player rail is named -- the window a two-read projection would expose.
	// Only a test sets it, and it runs with sess.mu held in the projecting goroutine, so
	// it may write the seat book directly and must not lock anything.
	projectHook func(*Session)
	// botStepHook runs inside botStep after the seat's projection and before the write, with
	// the session lock free -- the window a room-management write lands in while a bot
	// thinks. Only a test sets it: set before any loop starts; never mutated concurrently.
	// With the lock free it may call a store method that takes it.
	botStepHook func(*Session)
	// botRefused counts apply-gate refusals since the store was built, so a refusal that
	// keeps happening is visible in a test and in the paced refusal's log line. Reveal
	// returns and a step with no projection never reach the apply gate and are not counted.
	// An atomic, not a session field: the loop goroutine writes it and another may read it,
	// and one add per refusal is all the fast retry path costs.
	botRefused atomic.Int64
}

// NewStore creates the data directory and loads the leaderboard.
func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o755); err != nil {
		return nil, err
	}
	s := &Store{
		dir:       dir,
		now:       time.Now,
		sess:      map[string]*Session{},
		roomIndex: map[string]string{},
		// A counter that restarts at 1 hands out ids the accounts have already recorded, and the
		// account drops them as duplicates: after any restart, stats quietly stopped counting. A
		// clock-based start keeps ids growing across restarts without persisting anything.
		runCounter: time.Now().UnixNano(),
		limits:     newRateLimiter(),
		// Generous enough that no hand can hit it, tight enough to stop a runaway
		// client: twelve a second with a burst of sixty.
		seatLimits: newRateLimiterWith(12, 60),
		// Cursors post at 30 Hz by design; the per-sender floor (40 ms) is what bounds
		// them, so this bucket only exists to stop a flood that ignores the floor.
		cursorLimits: newRateLimiterWith(120, 240),
		botPace:      defaultBotPace,
		botFill:      botFillAfter,
		writeFile:    writeFileAtomic,
		drainTimeout: defaultDrainTimeout,
		tombstones:   map[string]struct{}{},
	}
	if err := s.loadBoard(); err != nil {
		return nil, err
	}
	// Drop session files and replays that are already past the idle TTL, so a restart
	// cannot resurrect a room (or a rejoin code) that the front page would not list.
	s.PruneOrphans(roomIdleTTL)
	s.reindexRooms()
	// A bot seat is a goroutine and a goroutine does not survive a restart, so put the loops
	// back for every room that has one. Without this a mid-game bot table waits forever.
	s.resumeBotLoops()
	return s, nil
}

// ---- sessions -----------------------------------------------------------

// JokerPick is the Jester pair a browser asked the deal to show, and whether the
// player chose it by hand (a hand pick outranks the set's own rule). An empty
// Pair asks the server to choose for the set.
type JokerPick struct {
	Pair   []string
	Custom bool
}

// Create starts a new session and returns it. A seed may be supplied by the
// player (maker runs, leaderboard-ineligible) or generated server-side.
func (s *Store) Create(seed string, theme string, rules engine.RuleOptions) (*Session, error) {
	return s.CreateWith(seed, theme, rules, JokerPick{})
}

// CreateWith is Create with the browser's Jester request. The deal resolves it
// against the set, so a stale pair from another deck can never leak in.
func (s *Store) CreateWith(seed string, theme string, rules engine.RuleOptions, pick JokerPick) (*Session, error) {
	return s.CreateWithOpening(seed, theme, rules, pick, nil, 1)
}

// CreateWithOpening is CreateWith for a lesson: the lesson authors its own board, so the deal is
// stated rather than searched. A nil opening is exactly CreateWith.
func (s *Store) CreateWithOpening(seed string, theme string, rules engine.RuleOptions, pick JokerPick, opening *engine.Opening, numPlayers int) (*Session, error) {
	// The lesson's own seat count, not a hard-coded 1: a two-seat lesson passed the boot replay (which deals
	// l.Seats) and was then dealt as a solo game, refusing the player at the first step (F11).
	if numPlayers <= 0 {
		numPlayers = 1
	}
	seedRandom := seed == ""
	if seedRandom {
		seed = engine.RandomSeed()
	}
	game, err := engine.NewGameWithOpening(engine.SetupOptions{
		Seed:       seed,
		SeedRandom: seedRandom,
		Theme:      theme,
		Jokers:     dealJokers(theme, pick.Pair, pick.Custom, seed),
		Rules:      rules,
		NumPlayers: numPlayers,
		Opening:    opening,
	}, engine.NewSeededRand(seed))
	if err != nil {
		return nil, err
	}

	s.runMu.Lock()
	s.runCounter++
	runID := s.runCounter
	s.runMu.Unlock()

	sess := &Session{
		ID:        newID(),
		Game:      game,
		CreatedAt: s.now(),
		UpdatedAt: s.now(),
		cache:     map[string]cachedAction{},
		RunID:     runID,
		Opening:   opening,
	}
	s.mu.Lock()
	s.sess[sess.ID] = sess
	s.mu.Unlock()
	// The answer hands the client a session id and a board it acts on at once, so the
	// snapshot is a confirmed write: queued under the lock, waited for outside it.
	sess.mu.Lock()
	s.startReplayLocked(sess, false)
	wait := s.persistConfirmedLocked(sess)
	sess.mu.Unlock()
	if err := wait.wait(); err != nil {
		return nil, err
	}
	return sess, nil
}

// Get returns a session, loading it from disk on a cache miss.
func (s *Store) Get(id string) (*Session, bool) {
	s.mu.RLock()
	sess, ok := s.sess[id]
	s.mu.RUnlock()
	if ok {
		return sess, true
	}
	if !validID(id) {
		return nil, false
	}
	loaded, err := s.load(id)
	if err != nil {
		return nil, false
	}
	// Two concurrent misses can both load the same file; the first one wins so
	// every caller shares a single Session (and its mutex) for a given id.
	s.mu.Lock()
	if existing, ok := s.sess[id]; ok {
		s.mu.Unlock()
		return existing, true
	}
	s.sess[id] = loaded
	s.mu.Unlock()
	return loaded, true
}

// Delete removes a session from memory and disk.
//
// The room code lives behind the session lock, and the store lock is never held
// while taking a session lock: read the code first, release, then take the store
// lock. Reading it under the store lock alone was the fourth face of F-3.
func (s *Store) Delete(id string) {
	s.mu.Lock()
	sess, ok := s.sess[id]
	s.mu.Unlock()
	// A deleted session cannot have a bot still playing it: the loop holds the Session by pointer and
	// would keep acting and writing to a game nobody can see.
	if ok && sess != nil {
		// One mutation before the stop: the epoch moves, the lesson goes and the session is marked dead,
		// so a /bot start that lands after this point has nothing to arm on (a bump alone left Tutorial
		// set, and a start reading the new epoch would arm a loop on a session being deleted).
		sess.mu.Lock()
		sess.botEpoch++
		// The sequence moves with the delete as well: a bot step already inside botStep took its
		// projection before this, and the stale-seq check is what refuses it. Without the bump it can
		// still apply an action to a session that is being removed.
		sess.Seq++
		sess.UpdatedAt = s.now()
		sess.Tutorial = ""
		sess.LessonStep = 0
		sess.LessonLeft = false
		sess.deleted = true
		sess.mu.Unlock()
		// The tombstone goes in with the flag, before the drain: a write that starts
		// after this point is dropped even if it never sees sess.deleted (a second
		// Session loaded for the id, a writer started by a handler that only holds the
		// pointer). No queued job can land after this, and the drain below is bounded
		// by drainTimeout so a stuck writer cannot hold the delete forever.
		s.tombstone(id)
		s.StopSoloBot(sess)
	}
	code := ""
	if ok && sess != nil {
		sess.mu.Lock()
		if sess.Room != nil {
			code = sess.Room.Code
		}
		sess.mu.Unlock()
	}
	s.mu.Lock()
	if code != "" {
		delete(s.roomIndex, code)
	}
	delete(s.sess, id)
	s.mu.Unlock()
	if ok && sess != nil {
		// Close the streams first: a deleted session's hub ticker kept running for
		// ever, one goroutine and one 60 ms ticker per session that ever streamed.
		s.CloseStreams(sess, "closed")
		// Finish anything already queued before removing the files it is writing to.
		// If the writer will not drain, its files are its own: the next GC sweep has
		// the rest of the session's life to try again, and a half-written log is
		// worse than a late delete.
		if !s.drainWrites(sess) {
			return
		}
	}
	s.deleteReplay(id)
	_ = os.Remove(s.sessionPath(id))
}

// Restart replaces the game inside an existing session, keeping the id so a
// client can stay on the same URL. The action cache is cleared.
func (s *Store) Restart(sess *Session, seed, theme string, rules engine.RuleOptions) error {
	return s.RestartWith(sess, seed, theme, rules, JokerPick{})
}

// RestartWith is Restart with the browser's Jester request, resolved the same way
// as a fresh deal.
func (s *Store) RestartWith(sess *Session, seed, theme string, rules engine.RuleOptions, pick JokerPick) error {
	return s.RestartWithOpening(sess, seed, theme, rules, pick, nil, 1)
}

// RestartWithOpening is RestartWith for a lesson: the same script, dealt again.
func (s *Store) RestartWithOpening(sess *Session, seed, theme string, rules engine.RuleOptions, pick JokerPick, opening *engine.Opening, numPlayers int) error {
	err := s.restartWithOpeningLocked(sess, seed, theme, rules, pick, opening, numPlayers)
	// After the mutation, never before: a /bot start that arms in the gap is stopped here, and one that
	// arms later sees the new epoch and the fresh deal it asked for.
	s.StopSoloBot(sess)
	return err
}

func (s *Store) restartWithOpeningLocked(sess *Session, seed, theme string, rules engine.RuleOptions, pick JokerPick, opening *engine.Opening, numPlayers int) error {
	if numPlayers <= 0 {
		numPlayers = 1
	}
	sess.mu.Lock()
	seedRandom := seed == ""
	if seedRandom {
		seed = engine.RandomSeed()
	}
	game, err := engine.NewGameWithOpening(engine.SetupOptions{
		Seed: seed, SeedRandom: seedRandom, Theme: theme,
		Jokers: dealJokers(theme, pick.Pair, pick.Custom, seed),
		Rules:  rules, NumPlayers: numPlayers, Opening: opening,
	}, engine.NewSeededRand(seed))
	if err != nil {
		sess.mu.Unlock()
		return err
	}
	// A new deal is a new epoch: a bot start that raced it must not arm a loop on the fresh game. The stop
	// happens after this lock is released, so a start that arms in between is stopped by it.
	sess.botEpoch++
	// The counter belongs to the store, not to this session: two restarts at the same moment must not
	// mint the same id, and an id already handed out cannot be reissued.
	s.runMu.Lock()
	s.runCounter++
	sess.RunID = s.runCounter
	s.runMu.Unlock()
	sess.Game = game
	sess.Opening = opening
	sess.Seq++
	sess.UpdatedAt = s.now()
	sess.Claimed = false
	sess.Counted = false
	sess.cache = map[string]cachedAction{}
	s.startReplayLocked(sess, false)
	// The fresh deal is the board the client is handed back, so its snapshot is a
	// confirmed write: enqueued under the lock, waited for after releasing it.
	wait := s.persistConfirmedLocked(sess)
	sess.mu.Unlock()
	return wait.wait()
}

// Apply runs an action against a session. It is the only writer of game state.
// expectedSeq < 0 disables the seq check (used by tests).
func (s *Store) Apply(sess *Session, actionID string, expectedSeq int, act engine.Action) (int, []engine.Event, []byte, error) {
	sess.mu.Lock()
	seq, events, body, records, wait, err := s.applyLocked(sess, actionID, expectedSeq, act)
	sess.mu.Unlock()
	// The solo action's answer carries the board the player acts on next, so its snapshot is a
	// confirmed write: enqueued under the lock above, waited for here with it released (D-99).
	// Both action paths have been queued since the 1.1.0 write queue (F-29), so this restores
	// the durability a pre-1.1.0 answer had, when the write happened under the lock.
	// Only a landed write marks the cached id safe to replay; a failed or timed-out wait
	// leaves it unconfirmed, and a retry gets a retryable error instead of this body.
	if err == nil && wait != nil {
		err = wait.wait()
		if actionID != "" {
			if err == nil {
				confirmCachedAction(sess, actionID, seq, wait)
			} else {
				failCachedAction(sess, actionID, seq, wait, err)
			}
		}
	}
	s.recordStats(sess, records)
	if err != nil {
		return seq, nil, nil, err
	}
	return seq, events, body, nil
}

// applyLocked is Apply with the session lock already held. It returns the stat records the caller must
// write once the lock is released, and the wait for the snapshot its answer depends on.
func (s *Store) applyLocked(sess *Session, actionID string, expectedSeq int, act engine.Action) (int, []engine.Event, []byte, []statRecord, *writeWait, error) {

	if actionID != "" {
		if cached, ok := sess.cache[actionID]; ok {
			// The cache answers before the sequence gate, so this check is the only
			// thing standing between an unlanded write and a 200 with a board.
			if cached.write != nil && !cached.confirmed {
				return cached.seq, nil, nil, nil, nil, errUnconfirmedAction
			}
			return cached.seq, cached.events, cached.body, nil, nil, nil
		}
	}
	if expectedSeq >= 0 && expectedSeq != sess.Seq {
		return sess.Seq, nil, nil, nil, nil, ErrStaleSeq
	}

	// The acting seat is captured before the transition: afterwards ActiveSeat may
	// already be the next seat, and the log would credit the wrong one (F-9).
	actor := sess.Game.ActiveSeat
	rng := engine.NewRandAt(sess.Game.Seed, sess.Game.RGNDraws)
	next, events, err := engine.Transition(sess.Game, act, rng)
	if err != nil {
		return sess.Seq, nil, nil, nil, nil, err
	}
	sess.Game = next
	sess.Seq++
	sess.UpdatedAt = s.now()

	records := s.recordFinishedRun(sess, next)

	body, err := actionBody(sess.Seq, events)
	if err != nil {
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
	s.enqueueStepLocked(sess, actor, act, sess.Game)
	wait := s.persistConfirmedLocked(sess)
	// Remember the write with the answer, not the answer alone: the entry stays
	// unconfirmed until Apply's wait succeeds. remember() itself is not a durability
	// signal — a failed or timed-out write must never turn a retry into a replay.
	if actionID != "" {
		sess.remember(actionID, cachedAction{seq: sess.Seq, events: events, body: body, write: wait})
	}
	return sess.Seq, events, body, records, wait, nil
}

// BindCreatorAccount records who started a solo run, before it deals. It takes the session lock and
// queues the write: the create handler used to assign the field directly, which is the kind of unlocked
// mutation that is harmless until something else reads it.
func (s *Store) BindCreatorAccount(sess *Session, sub, name string) {
	if sub == "" {
		return
	}
	sess.mu.Lock()
	sess.AccountSub = sub
	sess.AccountName = name
	s.enqueuePersistLocked(sess)
	sess.mu.Unlock()
}

// View returns a session's sequence number and client projection under its lock.
// Handlers must use this instead of touching sess.Game, which Apply rewrites.
func (s *Store) View(sess *Session) (int, engine.ClientState) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.Seq, engine.Snapshot(sess.Game)
}

// RuleSet returns the rules the current game was started with.
func (s *Store) RuleSet(sess *Session) engine.RuleOptions {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.Game.Rules
}

// Sequence returns the session's current sequence number.
func (s *Store) Sequence(sess *Session) int {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.Seq
}

// lastActive reads the session timestamp under its lock (GC holds the store lock
// when it calls this, so the order is store -> session everywhere).
func (s *Store) lastActive(sess *Session) time.Time {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.UpdatedAt
}

// ErrStaleSeq means the client acted on an out-of-date view.
var ErrStaleSeq = errors.New("stale sequence")

// ErrSeatPresent refuses a bot for a seat whose player is still at the table: a bot
// replaces an absent player, it does not take a turn from someone who is here.
var ErrSeatPresent = errors.New("seat_present")

// GC deletes sessions that have been idle for longer than ttl.
func (s *Store) GC(ttl time.Duration) int {
	cutoff := s.now().Add(-ttl)
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for id, sess := range s.sess {
		// A queued write that lands after the delete would recreate a headerless
		// replay file, which Verify then rejects. Wait for the next sweep instead.
		sess.mu.Lock()
		// "Pending" means queued OR being written right now: the writer takes the job
		// off the queue before it touches the disk, so an empty queue does not mean
		// the file is quiet.
		pending := (sess.outq != nil && len(sess.outq) > 0) || sess.writing
		sess.mu.Unlock()
		if pending {
			continue
		}
		if s.lastActive(sess).Before(cutoff) {
			// Retry any finished run whose account write failed while the disk was unavailable. It runs
			// outside every session lock (flushPendingStats takes only the queue's leaf mutex).
			s.flushPendingStats()
			if s.gcHook != nil {
				s.gcHook(sess)
			}
			// Drain outside the store lock so the writer can finish; if it will not,
			// the session stays for one more sweep.
			s.mu.Unlock()
			drained := s.drainWrites(sess)
			s.mu.Lock()
			if !drained {
				continue
			}
			if _, still := s.sess[id]; !still {
				continue
			}
			// The store lock was released for the drain, so the table could have woken
			// up and applied an action in that window. Deleting it then loses a live
			// game: the player's next poll 404s and the queued persist recreates a
			// headerless file. Re-check both the clock and the queue after the drain.
			sess.mu.Lock()
			woken := sess.UpdatedAt.After(cutoff) || sess.writing || (sess.outq != nil && len(sess.outq) > 0)
			if !woken {
				// Dead inside the same critical section as the check: a handler that
				// already holds this pointer and enqueues after the sweep must not write
				// the files it is about to remove (D-99, same rule as Delete).
				sess.deleted = true
			}
			sess.mu.Unlock()
			if woken {
				continue
			}
			s.tombstone(id)
			delete(s.sess, id)
			if sess.Room != nil {
				delete(s.roomIndex, sess.Room.Code)
			}
			s.CloseStreams(sess, "expired")
			_ = os.Remove(s.sessionPath(id))
			// Every log this session ever wrote, including the rotated ones from
			// play-again, goes with it (F-7, F-18).
			s.deleteReplays(id)
			n++
		}
	}
	return n
}

// PruneOrphans removes session files older than ttl on disk (for restarts). It never
// touches a session that is live in memory: an idle table with a connected stream may
// not have written for an hour, and deleting its file (or its replay) would leave the
// next action recreating a headerless log. A replay is removed only when its session
// file is gone, not because the log itself is old.
func (s *Store) PruneOrphans(ttl time.Duration) int {
	cutoff := s.now().Add(-ttl)
	s.mu.RLock()
	live := make(map[string]bool, len(s.sess))
	for id := range s.sess {
		live[id] = true
	}
	s.mu.RUnlock()

	dir := filepath.Join(s.dir, "sessions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		id := strings.TrimSuffix(e.Name(), ".json")
		if live[id] {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
		n++
	}
	// Re-read what is left: a session file that survived is not an orphan, whatever the
	// mtime of its replay.
	left, err := os.ReadDir(dir)
	if err != nil {
		return n
	}
	present := make(map[string]bool, len(left))
	for _, e := range left {
		present[strings.TrimSuffix(e.Name(), ".json")] = true
	}
	replays, err := os.ReadDir(filepath.Join(s.dir, "replays"))
	if err != nil {
		return n
	}
	for _, e := range replays {
		id := strings.SplitN(e.Name(), ".", 2)[0]
		if present[id] {
			continue
		}
		_ = os.Remove(filepath.Join(s.dir, "replays", e.Name()))
	}
	return n
}

func (s *Store) sessionPath(id string) string {
	return filepath.Join(s.dir, "sessions", id+".json")
}

// persist and persistLocked are deliberately gone (D-99): a session snapshot reaches the
// disk only through the session's queue, so no caller can do I/O under sess.mu again.
// Confirmed callers use persistConfirmedLocked and wait outside the lock.

func (s *Store) load(id string) (*Session, error) {
	raw, err := os.ReadFile(s.sessionPath(id))
	if err != nil {
		return nil, err
	}
	var sess Session
	if err := json.Unmarshal(raw, &sess); err != nil {
		return nil, err
	}
	// A rules or shuffle change invalidates old sessions rather than replaying
	// them under different semantics.
	if sess.Game.Version != engine.Version {
		return nil, errors.New("session version mismatch")
	}
	sess.cache = map[string]cachedAction{}
	return &sess, nil
}

// writeFileAtomic writes via a temp file and rename so a crash never leaves a
// half-written JSON document.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func newID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		// A constant id is worse than a crash: session ids, watch ids and replay
		// tickets would all collide and be guessable. crypto/rand does not fail on a
		// working host, and if it does the server cannot be trusted to identify
		// anything.
		panic("regicide: crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(buf)
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// ---- leaderboard --------------------------------------------------------

// Entry is one scored win.
type Entry struct {
	Name      string      `json:"name"`
	Tier      engine.Tier `json:"tier"`
	Theme     string      `json:"theme"`
	Jesters   int         `json:"jesters"`
	Turns     int         `json:"turns"`
	DurationS int         `json:"durationSeconds"`
	Seed      string      `json:"seed,omitempty"`
	// Account marks an entry submitted by a signed-in player. The hall shows a jester's cap beside it
	// (ADR-016): the board stays open to everyone, and the mark only says who was signed in.
	Account bool `json:"account,omitempty"`
	// Chaos records that the run used the shuffled-royal variant. Chaos runs are
	// currently not accepted on the board; the field keeps old entries readable.
	Chaos bool      `json:"chaos,omitempty"`
	At    time.Time `json:"at"`
}

// Leaderboard is the persisted board file.
type Leaderboard struct {
	SchemaVersion int     `json:"schemaVersion"`
	Entries       []Entry `json:"entries"`
}

const boardSchemaVersion = 1

// maxBoardPerTier keeps the board bounded: the file is rewritten on every submit
// and rankOf reads the whole list. Two hundred rows per tier is far more than a
// friends-only leaderboard will ever show.
const maxBoardPerTier = 200

func (s *Store) loadBoard() error {
	raw, err := os.ReadFile(filepath.Join(s.dir, "leaderboard.json"))
	if errors.Is(err, os.ErrNotExist) {
		s.board = Leaderboard{SchemaVersion: boardSchemaVersion}
		return nil
	}
	if err != nil {
		return err
	}
	var board Leaderboard
	if err := json.Unmarshal(raw, &board); err != nil {
		// A corrupt board must not stop the server: keep a copy and start fresh.
		_ = writeFileAtomic(filepath.Join(s.dir, "leaderboard.corrupt.json"), raw)
		s.board = Leaderboard{SchemaVersion: boardSchemaVersion}
		return nil
	}
	s.board = board
	return nil
}

// Submit records a win. Eligibility is decided here, server-side: only wins from
// server-chosen seeds count, and only once per session.
func (s *Store) Submit(sess *Session, name string) (Entry, int, error) {
	// A signed-in run enters under the account's own name: the cap says it was played on an account, and
	// that is the name the player can change in profile. Resolved before the session lock, because the
	// account store has its own lock and nesting them is how lock-order bugs start.
	sess.mu.Lock()
	sub := sess.AccountSub
	sess.mu.Unlock()
	accountName := ""
	if sub != "" && s.auth != nil {
		if acct, ok := s.auth.Get(sub); ok {
			accountName = acct.Name
		}
	}
	if accountName != "" {
		// A signed-in run used the account name verbatim, and account names are longer and wider than the
		// hall's rule (20 runes, any script, no profanity check): the public board printed whatever a
		// provider returned, past ValidateName entirely (C14). Sanitising here is the boundary that matters.
		accountName = hallName(accountName)
	}
	if accountName == "" {
		if err := ValidateName(name); err != nil {
			return Entry{}, 0, err
		}
	} else {
		name = accountName
	}

	sess.mu.Lock()
	if sess.Claimed {
		sess.mu.Unlock()
		return Entry{}, 0, ErrAlreadyClaimed
	}
	if sess.Game.Phase != engine.Won {
		sess.mu.Unlock()
		return Entry{}, 0, ErrNotEligible
	}
	if !sess.Game.SeedRandom {
		sess.mu.Unlock()
		return Entry{}, 0, ErrNotEligible
	}
	// Only the standard ruleset is comparable. An allow-list (rather than a list
	// of exclusions) means a future easier option cannot silently create a hole.
	if sess.Game.Rules != engine.DefaultRules() {
		sess.mu.Unlock()
		return Entry{}, 0, ErrNotEligible
	}
	entry := Entry{
		Name:    name,
		Tier:    engine.TierFor(sess.Game.JestersUsed),
		Theme:   sess.Game.Theme,
		Jesters: sess.Game.JestersUsed,
		Turns:   sess.Game.TurnNo,
		Chaos:   sess.Game.Rules.Chaos,
		// The cap is for signed-in runs only, and the session knows: the account bound at creation.
		Account:   sess.AccountSub != "",
		DurationS: int(sess.UpdatedAt.Sub(sess.CreatedAt).Seconds()),
		At:        s.now().UTC(),
	}
	sess.Claimed = true
	sess.mu.Unlock()

	// The lock covers the write as well as the mutation: releasing it first let two
	// concurrent submits persist out of order, and the older snapshot won on disk.
	s.boardMu.Lock()
	// The board as it was, so a failed write can be undone exactly: the claim is released below and the
	// player may retry, and a retry on top of a half-applied append recorded the run twice (the recheck
	// found that the first version left the entry in memory).
	prior := append([]Entry(nil), s.board.Entries...)
	s.board.Entries = append(s.board.Entries, entry)
	trimBoard(&s.board, maxBoardPerTier)
	s.board.SchemaVersion = boardSchemaVersion
	payload, err := json.MarshalIndent(s.board, "", " ")
	if err == nil {
		err = writeFileAtomic(filepath.Join(s.dir, "leaderboard.json"), payload)
	}
	if err != nil {
		s.board.Entries = prior
	}
	s.boardMu.Unlock()
	if err != nil {
		// The board write failed, so nothing was recorded: release the claim or the client gets a 500 and
		// can never retry, because ErrAlreadyClaimed would refuse every later submit (C15).
		sess.mu.Lock()
		sess.Claimed = false
		sess.mu.Unlock()
		return Entry{}, 0, err
	}
	// The win is on the board; only the session's claim flag still needs to reach the disk,
	// so this is a QUEUED write: the rank the client is handed does not depend on it, and
	// a claim that loses its race with a crash is caught by the 409 on a retry.
	sess.mu.Lock()
	s.enqueuePersistLocked(sess)
	sess.mu.Unlock()

	rank := s.rankOf(entry)
	return entry, rank, nil
}

// Errors for leaderboard submission.
var (
	ErrAlreadyClaimed = errors.New("this game was already submitted")
	ErrNotEligible    = errors.New("this game is not eligible for the leaderboard")
	ErrBadName        = errors.New("name must be 2-16 letters, numbers, spaces, - or _")
)

// trimBoard drops the worst entries so each tier holds at most per entries. It
// runs under boardMu, after the new entry is appended.
func trimBoard(board *Leaderboard, per int) {
	if len(board.Entries) <= per {
		return
	}
	byTier := map[engine.Tier][]Entry{}
	for _, e := range board.Entries {
		byTier[e.Tier] = append(byTier[e.Tier], e)
	}
	kept := make([]Entry, 0, len(board.Entries))
	for _, list := range byTier {
		sortEntries(list)
		if len(list) > per {
			list = list[:per]
		}
		kept = append(kept, list...)
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].At.Before(kept[j].At) })
	board.Entries = kept
}

// sortEntries orders one tier: fewest turns, then fastest, then oldest.
func sortEntries(list []Entry) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Turns != list[j].Turns {
			return list[i].Turns < list[j].Turns
		}
		if list[i].DurationS != list[j].DurationS {
			return list[i].DurationS < list[j].DurationS
		}
		return list[i].At.Before(list[j].At)
	})
}

// Top returns the best entries per tier (fewest turns, then fastest).
func (s *Store) Top(limit int) map[engine.Tier][]Entry {
	if limit <= 0 {
		limit = 20
	}
	s.boardMu.Lock()
	entries := append([]Entry(nil), s.board.Entries...)
	s.boardMu.Unlock()

	byTier := map[engine.Tier][]Entry{}
	for _, e := range entries {
		byTier[e.Tier] = append(byTier[e.Tier], e)
	}
	for tier := range byTier {
		list := byTier[tier]
		sortEntries(list)
		if len(list) > limit {
			list = list[:limit]
		}
		byTier[tier] = list
	}
	return byTier
}

func (s *Store) rankOf(entry Entry) int {
	list := s.Top(1000)[entry.Tier]
	for i, e := range list {
		if e.At.Equal(entry.At) && e.Name == entry.Name {
			return i + 1
		}
	}
	return 0
}

// ValidateName enforces the nickname policy: 2-16 visible characters from a safe
// set, normalised whitespace, no obvious slurs.
// hallName makes an account name safe to print on the public board: the hall's own alphabet, its length
// bound, and its profanity rule. It falls back to "Player" rather than refusing the submit -- the run is
// legitimate even when the provider's display name is not printable.
func hallName(name string) string {
	trimmed := normaliseName(name)
	var b strings.Builder
	for _, r := range trimmed {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == ' ', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if runes := []rune(out); len(runes) > 16 {
		out = strings.TrimSpace(string(runes[:16]))
	}
	if len([]rune(out)) < 2 || hasProfanity(out) {
		return "Player"
	}
	return out
}

func ValidateName(name string) error {
	trimmed := normaliseName(name)
	if n := len([]rune(trimmed)); n < 2 || n > 16 {
		return ErrBadName
	}
	for _, r := range trimmed {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == ' ', r == '-', r == '_':
		case r > 127:
			return ErrBadName
		default:
			return ErrBadName
		}
	}
	if hasProfanity(trimmed) {
		return ErrBadName
	}
	return nil
}

func normaliseName(name string) string {
	out := make([]rune, 0, len(name))
	lastSpace := false
	for _, r := range name {
		if r == '\t' || r == '\n' || r == '\r' {
			r = ' '
		}
		if r == ' ' {
			if lastSpace || len(out) == 0 {
				continue
			}
			lastSpace = true
		} else {
			lastSpace = false
		}
		out = append(out, r)
	}
	for len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
	}
	return string(out)
}

var blockedWords = []string{"fuck", "shit", "cunt", "nigger", "faggot", "rape"}

func hasProfanity(name string) bool {
	lower := make([]rune, 0, len(name))
	for _, r := range name {
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		lower = append(lower, r)
	}
	s := string(lower)
	for _, w := range blockedWords {
		if contains(s, w) {
			return true
		}
	}
	return false
}

func contains(haystack, needle string) bool {
	if len(needle) == 0 || len(haystack) < len(needle) {
		return false
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

// ---- rate limiting ------------------------------------------------------

type bucket struct {
	tokens float64
	last   time.Time
}

type rateLimiter struct {
	mu        sync.Mutex
	buckets   map[string]*bucket
	rate      float64
	burst     float64
	now       func() time.Time
	lastSweep time.Time
}

// idleBucketTTL is how long an untouched bucket is kept. A bucket that has been
// idle for longer has refilled to burst anyway, so dropping it changes nothing
// about the budget, only about memory.
const idleBucketTTL = 10 * time.Minute

func newRateLimiter() *rateLimiter {
	return &rateLimiter{buckets: map[string]*bucket{}, rate: 10, burst: 30, now: time.Now}
}

// newRateLimiterWith is the same bucket with an explicit rate and burst, for the
// per-seat action budget (T8.6).
func newRateLimiterWith(rate, burst float64) *rateLimiter {
	return &rateLimiter{buckets: map[string]*bucket{}, rate: rate, burst: burst, now: time.Now}
}

// sweep drops idle buckets. Callers hold l.mu.
func (l *rateLimiter) sweep(now time.Time) {
	if !l.lastSweep.IsZero() && now.Sub(l.lastSweep) < idleBucketTTL/2 {
		return
	}
	for k, b := range l.buckets {
		if now.Sub(b.last) > idleBucketTTL {
			delete(l.buckets, k)
		}
	}
	l.lastSweep = now
}

func (l *rateLimiter) bucketCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// allow consumes one token for key; false means the caller is over budget.
func (l *rateLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	// Periodic, not per-insert: a spoofed-IP flood must not pay an O(n) walk on
	// every request (that is quadratic), and idle buckets have refilled to burst
	// long before the TTL, so a coarser sweep costs nothing in accuracy.
	l.sweep(now)
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// reindexRooms rebuilds the room-code index from the sessions on disk, so a
// restart keeps every table that is mid-game reachable by its code.
func (s *Store) reindexRooms() {
	entries, err := os.ReadDir(filepath.Join(s.dir, "sessions"))
	if err != nil {
		return
	}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(s.dir, "sessions", e.Name()))
		if err != nil {
			continue
		}
		var sess Session
		if err := json.Unmarshal(raw, &sess); err != nil || sess.Room == nil {
			continue
		}
		if sess.Game.Version != engine.Version && !sess.Room.Lobby {
			continue // the loader would discard it anyway
		}
		s.roomIndex[sess.Room.Code] = sess.ID
	}
}

// standardRules reports whether a run played the shipped rules. SoloJester is normalised away: a room
// forces it off (there is no solo Jester at a table), so a raw comparison filed every co-op game under
// "other" and the two/three/four-player rows could never populate in a real room.
func standardRules(r engine.RuleOptions, room bool) bool {
	if room {
		// A room forces SoloJester off; that is not a choice the table made, so it must not demote the row.
		// LegacySoloYield is accepted on decode and ignored by the engine, so it cannot demote one either.
		r.SoloJester = engine.DefaultRules().SoloJester
		r.LegacySoloYield = engine.DefaultRules().LegacySoloYield
	}
	return r == engine.DefaultRules()
}

// statRecord is one account's result for a finished run, collected under the session lock and written
// after it is released. Recording inside the lock meant every finished signed-in game fsynced
// accounts.json while the table's projections waited on it (the F-29 stall class).
type statRecord struct {
	sub   string
	row   string
	win   bool
	medal int
	runID int64
}

// pendingStat is a finished run whose account write failed, kept for a bounded retry.
type pendingStat struct {
	sessID   string
	records  []statRecord
	attempts int
}

// statsRetryAttempts is how many flushes a queued run gets before it is declared lost, with a log line.
const statsRetryAttempts = 3

// recordStats writes the collected records. It takes no session lock and is safe to call from the
// action path once Apply has released it.
//
// A failed write does NOT latch the run as counted. The previous shape kept a log line and nothing else: the
// session was already marked Counted under its lock, so one failed accounts.json write (a full disk, an
// ENOSPC) dropped that game forever and nothing retried it (C7). Now the run is latched only after a
// successful write, and a failure lands in a bounded retry queue that GC and shutdown flush.
func (s *Store) recordStats(sess *Session, records []statRecord) {
	if s.auth == nil || len(records) == 0 {
		return
	}
	if err := s.writeStatRecords(records); err != nil {
		s.queueStatRecords(sess, records, err)
		return
	}
	s.markCounted(sess)
}

// writeStatRecords is the one place the account file is updated for a finished run.
func (s *Store) writeStatRecords(records []statRecord) error {
	for _, r := range records {
		if err := s.auth.RecordStats(r.sub, r.row, r.win, r.medal, r.runID); err != nil {
			return err
		}
	}
	return nil
}

// markCounted latches the run after its records are safely written.
func (s *Store) markCounted(sess *Session) {
	if sess == nil {
		return
	}
	sess.mu.Lock()
	sess.Counted = true
	sess.mu.Unlock()
}

// queueStatRecords keeps a run whose write failed, so a later attempt can record it.
func (s *Store) queueStatRecords(sess *Session, records []statRecord, cause error) {
	id := ""
	if sess != nil {
		id = sess.ID
	}
	s.statsMu.Lock()
	s.pendingStats = append(s.pendingStats, pendingStat{sessID: id, records: records})
	queued := len(s.pendingStats)
	s.statsMu.Unlock()
	if s.logf != nil {
		s.logf("stats: run %d could not be written (%v); queued for retry (%d pending)", records[0].runID, cause, queued)
	}
}

// flushPendingStats retries queued runs. It is bounded on purpose: three attempts, then one loud line per
// lost run, because an unbounded queue that never succeeds is a memory leak with a nicer name.
func (s *Store) flushPendingStats() {
	s.statsMu.Lock()
	items := s.pendingStats
	s.pendingStats = nil
	s.statsMu.Unlock()
	if len(items) == 0 || s.auth == nil {
		return
	}
	var keep []pendingStat
	for _, it := range items {
		if err := s.writeStatRecords(it.records); err == nil {
			if sess, ok := s.Get(it.sessID); ok {
				s.markCounted(sess)
			}
			continue
		}
		it.attempts++
		if it.attempts >= statsRetryAttempts {
			if s.logf != nil {
				s.logf("stats: giving up on run %d after %d attempts; that game is not recorded", it.records[0].runID, it.attempts)
			}
			continue
		}
		keep = append(keep, it)
	}
	if len(keep) > 0 {
		s.statsMu.Lock()
		s.pendingStats = append(s.pendingStats, keep...)
		s.statsMu.Unlock()
	}
}

// recordFinishedRun decides who the run counts for. It runs under the session lock, so it collects and
// returns; the caller writes the records after unlocking.
func (s *Store) recordFinishedRun(sess *Session, next engine.Game) []statRecord {
	if !(next.Phase == engine.Won || next.Phase == engine.Lost) {
		return nil
	}
	if !next.SeedRandom {
		// A chosen seed records nothing: not a row, not a medal. Counted keeps a retry from re-checking,
		// and there is no write to fail, so it is safe to latch at decision time here.
		sess.Counted = true
		return nil
	}
	if sess.Counted {
		return nil
	}
	// solo
	if sess.Room == nil {
		if sess.AccountSub == "" {
			// drop run, keep Counted false
			return nil
		}
		win := next.Phase == engine.Won
		medal := 0
		if win {
			medal = next.JestersUsed
		}
		row := "other"
		// A solo run with the Solo Jester switched off is not the shipped ruleset: ADR-016 files it as
		// Other, and it cannot mint a medal.
		if standardRules(next.Rules, false) {
			row = "solo"
		}
		return []statRecord{{sub: sess.AccountSub, row: row, win: win, medal: medal, runID: sess.RunID}}
	}
	// coop
	records := make([]statRecord, 0, len(sess.Room.Seats))
	n := len(sess.Room.Seats)
	row := "other"
	if standardRules(next.Rules, true) {
		// No case for one seat: Start refuses a table with fewer than two, so a room can never be solo.
		switch n {
		case 2:
			row = "twoP"
		case 3:
			row = "threeP"
		case 4:
			row = "fourP"
		}
	}
	for i := range sess.Room.Seats {
		rs := &sess.Room.Seats[i]
		sub := rs.AccountSub
		if sub == "" {
			continue
		}
		if rs.Kicked {
			// The host removed this player. That is not a loss they chose, and it is not a win: no row.
			continue
		}
		seatWin := next.Phase == engine.Won
		if rs.Bot || rs.Left {
			seatWin = false
		}
		seatMedal := 0
		if !rs.Bot && !rs.Left && seatWin {
			seatMedal = next.JestersUsed
		}
		records = append(records, statRecord{sub: sub, row: row, win: seatWin, medal: seatMedal, runID: sess.RunID})
	}
	return records
}
