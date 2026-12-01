package server

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"regicide/engine"
	"regicide/tutorial"
)

// maxBody bounds request bodies; every payload is tiny.
const maxBody = 8 << 10

// sessionResponse is the shape every session endpoint returns.
type sessionResponse struct {
	SessionID string             `json:"sessionId"`
	Seq       int                `json:"seq"`
	State     engine.ClientState `json:"state"`
	Events    []engine.Event     `json:"events,omitempty"`
	// Tutorial is set for a lesson session and absent otherwise. It rides on every
	// response, not just the create one, so a reload mid-lesson keeps its strip.
	Tutorial *tutorialPayload `json:"tutorial,omitempty"`
	// StateBehind says the saved file is older than the session: a snapshot was lost and no
	// later one has landed. Omitted when fine, because the browser reads an absent flag as
	// "caught up". A solo player had no way to be told before 1.1.2.
	StateBehind bool `json:"stateBehind,omitempty"`
}

// tutorialPayload is what the client needs to run a lesson: which lesson, and its steps in
// their parsed form (the server owns the expect grammar; the browser never re-parses it).
type tutorialPayload struct {
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Chapter  int             `json:"chapter,omitempty"`
	Focus    string          `json:"focus,omitempty"`
	Cards    []tutorial.Card `json:"cards,omitempty"`
	Expected string          `json:"expected,omitempty"`
	Chapters []string        `json:"chapters,omitempty"`
	Steps    []tutorial.Step `json:"steps"`
	// Step is how many steps the session has matched, and Left says the player played
	// something else. The server owns this, so a reload, a second tab and a restart all
	// agree; the browser renders it and never guesses.
	Step int  `json:"step"`
	Left bool `json:"left"`
}

// lessonPayload is one entry in the menu's list.
type lessonPayload struct {
	ID    string          `json:"id"`
	Title string          `json:"title"`
	Blurb string          `json:"blurb"`
	Seats int             `json:"seats"`
	Steps []tutorial.Step `json:"steps"`
}

type createRequest struct {
	Seed  string              `json:"seed"`
	Theme string              `json:"theme"`
	Rules *engine.RuleOptions `json:"rules"`
	// Jokers is the browser's Jester pair request. Custom says the player picked
	// it by hand, which outranks the set's generated pair.
	Jokers       []string `json:"jokers"`
	JokersCustom bool     `json:"jokersCustom"`
	// Tutorial names a lesson. When set, the lesson owns the seed, theme and rules:
	// a player cannot change the script under themselves, and a named seed keeps the
	// run out of the hall and out of the stats (ADR-016).
	Tutorial string `json:"tutorial"`
}

type actionRequest struct {
	ActionID    string          `json:"actionId"`
	ExpectedSeq *int            `json:"expectedSeq"`
	Action      json.RawMessage `json:"action"`
}

type submitRequest struct {
	SessionID string `json:"sessionId"`
	Name      string `json:"name"`
}

// handleSessionsCreate handles POST /api/sessions.
func (s *Server) handleSessionsCreate(w http.ResponseWriter, r *http.Request) {
	if !s.limits.allow(s.clientIP(r)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "slow down"})
		return
	}
	var req createRequest
	if err := decodeBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	rules := engine.DefaultRules()
	if req.Rules != nil {
		rules = *req.Rules
	}
	seed := strings.TrimSpace(req.Seed)
	lesson, hasLesson, err := s.lessonFor(req.Tutorial)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such lesson"})
		return
	}
	if hasLesson {
		// The lesson owns the deal. A player cannot re-seed a script and then be told
		// their moves are wrong, and the named seed is what keeps the run out of the
		// hall and out of the stats.
		seed = lesson.Seed
		rules = lesson.Rules
		if lesson.ThemeInherit {
			// inherit player theme: leave req.Theme as-is
		} else {
			req.Theme = lesson.Theme
		}
	}
	if seed != "" && !engine.ValidSeed(seed) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "seed must be 1-32 letters or digits (hyphens and spaces are ignored)"})
		return
	}
	var opening *engine.Opening
	if hasLesson {
		opening = lesson.Opening
	}
	sess, err := s.store.CreateWithOpening(seed, s.themeOrDefault(req.Theme), rules, JokerPick{Pair: req.Jokers, Custom: req.JokersCustom}, opening, lessonSeats(lesson, hasLesson))
	if err != nil {
		writeRoomError(w, err)
		return
	}
	if s.auth.Enabled() {
		if acct, ok := s.auth.Identity(r); ok {
			s.store.BindCreatorAccount(sess, acct.Sub, acct.Name)
		}
	}
	seq, state := s.store.View(sess)
	if hasLesson {
		// Stored on the session, so a reload, a restart and the end sheet all agree
		// that this run is a lesson rather than a practice game.
		s.store.setTutorial(sess, lesson.ID)
	}
	s.sessionsTotal.Add(1)
	writeJSON(w, http.StatusCreated, sessionResponse{SessionID: sess.ID, Seq: seq, State: state, Tutorial: s.tutorialPayloadFor(sess), StateBehind: s.store.StateBehind(sess)})
}

// handleSessionRoutes dispatches /api/sessions/{id} and its sub-paths.
func (s *Server) handleSessionRoutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	id := parts[0]
	sess, ok := s.store.Get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	// A co-op table has its own routes, and every guarantee it makes — seat tokens,
	// the turn gate, the withheld seed, the host-only replay — lives there. The solo
	// routes key on a static session id, so accepting a room here would bypass all of
	// them: the id is a capability, not a credential (F-30).
	if _, _, isRoom := s.store.roomFacts(sess); isRoom {
		if len(parts) >= 2 && (parts[1] == "bot" || (len(parts) >= 3 && parts[1] == "lesson" && parts[2] == "finish")) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "room session"})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}

	switch {
	case len(parts) == 1:
		switch r.Method {
		case http.MethodGet:
			seq, state := s.store.View(sess)
			writeJSON(w, http.StatusOK, sessionResponse{SessionID: sess.ID, Seq: seq, State: state, Tutorial: s.tutorialPayloadFor(sess), StateBehind: s.store.StateBehind(sess)})
		case http.MethodDelete:
			s.store.Delete(id)
			w.WriteHeader(http.StatusNoContent)
		default:
			methodNotAllowed(w, "GET, DELETE")
		}
	case len(parts) == 2 && parts[1] == "actions":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, "POST")
			return
		}
		s.handleAction(w, r, sess)
	case len(parts) == 3 && parts[1] == "replay" && parts[2] == "ticket":
		// The browser viewer cannot send a session header either. A solo session id is
		// already the credential for its actions and its log, so it may mint the same
		// short-lived viewer ticket the co-op host does (D-47).
		if r.Method != http.MethodPost {
			methodNotAllowed(w, "POST")
			return
		}
		ticket, seconds := s.store.ReplayTicket(sess)
		writeJSON(w, http.StatusOK, map[string]any{"ticket": ticket, "seconds": seconds})
	case len(parts) == 2 && parts[1] == "replay":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		raw, ok := s.store.replayFile(id)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no replay recorded"})
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Disposition", `attachment; filename="regicide-`+id[:8]+`.jsonl"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	case len(parts) == 2 && parts[1] == "restart":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, "POST")
			return
		}
		var req createRequest
		if err := decodeBody(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		rules := s.store.RuleSet(sess)
		if req.Rules != nil {
			rules = *req.Rules
		}
		seed := strings.TrimSpace(req.Seed)
		if seed != "" && !engine.ValidSeed(seed) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "seed must be 1-32 letters or digits (hyphens and spaces are ignored)"})
			return
		}
		var opening *engine.Opening
		lessonID := s.store.tutorialOf(sess)
		lesson, hasLesson := tutorial.Lesson{}, lessonID != ""
		if lessonID != "" {
			// A lesson restarts as itself: the script is the point, and a re-deal under a
			// random seed would silently turn the lesson into a practice run — and, since a
			// random seed is hall-eligible, into a scored one.
			l, err := s.tutorials.Get(lessonID)
			lesson = l
			if err != nil {
				// The session says "lesson" but the registry does not know it. Refusing is
				// the only safe answer: falling through would deal a random, eligible game
				// under a lesson's identity.
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "that lesson is no longer available"})
				return
			}
			seed, rules = lesson.Seed, lesson.Rules
			opening = lesson.Opening
			if !lesson.ThemeInherit {
				req.Theme = lesson.Theme
			}
		}
		if err := s.store.RestartWithOpening(sess, seed, s.themeOrDefault(req.Theme), rules, JokerPick{Pair: req.Jokers, Custom: req.JokersCustom}, opening, lessonSeats(lesson, hasLesson)); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not restart"})
			return
		}
		if s.store.tutorialOf(sess) != "" {
			// A re-deal is a fresh lesson: the script starts again with the deal.
			s.store.setLessonState(sess, 0, false)
		}
		seq, state := s.store.View(sess)
		writeJSON(w, http.StatusOK, sessionResponse{SessionID: sess.ID, Seq: seq, State: state, Tutorial: s.tutorialPayloadFor(sess), StateBehind: s.store.StateBehind(sess)})
	case len(parts) == 3 && parts[1] == "lesson" && parts[2] == "next":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, "POST")
			return
		}
		s.handleLessonNext(w, r, sess)
	case len(parts) == 3 && parts[1] == "lesson" && parts[2] == "finish":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, "POST")
			return
		}
		s.handleLessonFinish(w, r, sess)
	case len(parts) == 2 && parts[1] == "bot":
		switch r.Method {
		case http.MethodPost:
			s.handleBotStart(w, r, sess)
		case http.MethodDelete:
			s.handleBotStop(w, r, sess)
		default:
			methodNotAllowed(w, "POST, DELETE")
		}
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	}
}

func (s *Server) handleLessonNext(w http.ResponseWriter, r *http.Request, sess *Session) {
	var req struct {
		ActionID string `json:"actionId"`
	}
	_ = decodeBody(r, &req)

	// Idempotency: a repeated actionId is answered from the session cache without
	// moving the lesson a second time, matching handleAction's behaviour.
	sess.mu.Lock()
	if req.ActionID != "" {
		if cached, ok := sess.cache[req.ActionID]; ok {
			seq := cached.seq
			sess.mu.Unlock()
			seq, state := s.store.View(sess)
			_ = seq
			writeJSON(w, http.StatusOK, sessionResponse{SessionID: sess.ID, Seq: seq, State: state, Tutorial: s.tutorialPayloadFor(sess), StateBehind: s.store.StateBehind(sess)})
			return
		}
	}
	id, step, left := sess.Tutorial, sess.LessonStep, sess.LessonLeft
	sess.mu.Unlock()

	if id == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no lesson"})
		return
	}
	lesson, err := s.tutorials.Get(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "that lesson is no longer available"})
		return
	}
	if left || step >= len(lesson.Steps) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "lesson finished", "tutorial": s.tutorialPayloadFor(sess)})
		return
	}
	cur := lesson.Steps[step]
	kind := cur.Kind
	if kind != "tour" && kind != "watch" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "not a tour step", "tutorial": s.tutorialPayloadFor(sess)})
		return
	}

	sess.mu.Lock()
	sess.LessonStep = step + 1
	sess.LessonLeft = false
	s.store.enqueuePersistLocked(sess)
	seq := sess.Seq
	if req.ActionID != "" {
		sess.remember(req.ActionID, cachedAction{seq: seq, events: nil, body: nil})
	}
	sess.mu.Unlock()
	_, state := s.store.View(sess)

	writeJSON(w, http.StatusOK, sessionResponse{SessionID: sess.ID, Seq: seq, State: state, Tutorial: s.tutorialPayloadFor(sess), StateBehind: s.store.StateBehind(sess)})
}

func (s *Server) handleLessonFinish(w http.ResponseWriter, r *http.Request, sess *Session) {
	id, step, left := s.store.lessonState(sess)
	if id == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no lesson"})
		return
	}
	lesson, err := s.tutorials.Get(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "that lesson is no longer available"})
		return
	}
	if left || step < len(lesson.Steps) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "lesson not complete", "tutorial": s.tutorialPayloadFor(sess)})
		return
	}
	// Handing the game over means the lesson is no longer attached: the run keeps its named seed (so it
	// still records nothing) but a reload must not restore a strip that offers to rewind into a script
	// the player has already finished.
	//
	// It also ends the bot. The hand-over's whole point is that the PLAYER takes the seat back; a loop
	// left running kept playing after "Keep playing", and after a Restart Run it played a fresh,
	// hall-eligible game -- the takeover the /bot guard exists to prevent.
	// Mutation first, stop second: the epoch and the sequence move in one lock, so a /bot start that read
	// the old epoch is refused, and any loop that slipped in before the stop is stopped just below. Stop
	// first and a start can arm in the window between the stop and the mutation, which is the race.
	s.store.HandOverLesson(sess)
	s.store.StopSoloBot(sess)
	seq, state := s.store.View(sess)
	writeJSON(w, http.StatusOK, sessionResponse{SessionID: sess.ID, Seq: seq, State: state, Tutorial: s.tutorialPayloadFor(sess), StateBehind: s.store.StateBehind(sess)})
}

func (s *Server) handleBotStart(w http.ResponseWriter, r *http.Request, sess *Session) {
	// A bot finishes a LESSON, nothing else. The hand-over offers it because a scripted game is not
	// scored; a real run must never be played by a bot, and a stray or stale request used to be able to
	// put one at the table (the banner a player saw appear over their own game).
	if s.tutorialPayloadFor(sess) == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "bot_needs_a_lesson"})
		return
	}
	// refuse live human action in flight: reveal in progress
	sess.mu.Lock()
	inFlight := !sess.revealUntil.IsZero() && sess.revealUntil.After(time.Now())
	sess.mu.Unlock()
	if inFlight {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "action in flight"})
		return
	}
	// The epoch read here is what makes a start race-safe: a hand-over, re-deal or delete between this
	// line and the arm bumps it, and the arm refuses.
	epoch := s.store.BotEpoch(sess)
	start, stop, done := s.store.StartSoloBot(sess, epoch)
	if !start && stop == nil {
		// Refused under the lock: the epoch moved, or there is no lesson any more. Starting a bot on a
		// game the player has taken back (or that was re-dealt or deleted) is the takeover this guards.
		writeJSON(w, http.StatusConflict, map[string]string{"error": "bot_needs_a_lesson"})
		return
	}
	goStartBot(s.store, sess, start, stop, done)
	seq, state := s.store.View(sess)
	writeJSON(w, http.StatusOK, sessionResponse{SessionID: sess.ID, Seq: seq, State: state, Tutorial: s.tutorialPayloadFor(sess), StateBehind: s.store.StateBehind(sess)})
}

func (s *Server) handleBotStop(w http.ResponseWriter, r *http.Request, sess *Session) {
	s.store.StopSoloBot(sess)
	seq, state := s.store.View(sess)
	writeJSON(w, http.StatusOK, sessionResponse{SessionID: sess.ID, Seq: seq, State: state, Tutorial: s.tutorialPayloadFor(sess), StateBehind: s.store.StateBehind(sess)})
}

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request, sess *Session) {
	var req actionRequest
	if err := decodeBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	act, err := decodeAction(req.Action)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	// Without an explicit expectedSeq, fall back to the server's current seq
	// rather than disabling the check: a second tab must not slip a stale move in.
	expected := s.store.Sequence(sess)
	if req.ExpectedSeq != nil {
		expected = *req.ExpectedSeq
	}

	// A retry of the same actionId is answered from the session's cache without moving the
	// board, so it must not be judged against the lesson a second time — that marked the
	// player as off-script for their own retry.
	seqBefore := s.store.Sequence(sess)
	seq, events, _, err := s.store.Apply(sess, req.ActionID, expected, act)
	switch {
	case errors.Is(err, ErrStaleSeq):
		_, state := s.store.View(sess)
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "stale",
			"seq":   seq,
			"state": state,
			// The strip travels with the conflict: a second tab that just learned it was
			// stale must also learn where the script actually is.
			"tutorial": s.tutorialPayloadFor(sess),
		})
		return
	case errors.Is(err, engine.ErrIllegal):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	case errors.Is(err, errWriteFailed), errors.Is(err, errWriteWaitTimeout), errors.Is(err, errWriteQueueFull):
		// The move was applied in memory but its confirmed snapshot did not land. The action path's
		// mapper gives the client the redacted retry code, never 500 with err.Error() and the
		// data-directory path a filesystem failure carries.
		writeRoomError(w, err)
		return
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not apply the action"})
		return
	}

	// Judge the lesson against the action the ENGINE accepted, not the one the browser
	// claims to have sent, and only when the board actually moved.
	if seq != seqBefore {
		s.noteLesson(sess, act)
	}
	_, state := s.store.View(sess)
	writeJSON(w, http.StatusOK, sessionResponse{
		SessionID:   sess.ID,
		Seq:         seq,
		State:       state,
		Events:      events,
		Tutorial:    s.tutorialPayloadFor(sess),
		StateBehind: s.store.StateBehind(sess),
	})
}

// decodeAction translates the wire action into an engine action.
// decodeAction accepts the client's wire form by handing it to the engine's own codec.
// It used to restate every field here, so the HTTP surface and the replay reader were
// two independent parsers of the same JSON: an action could be accepted over the wire
// and be unreadable in its own log, or read from a log and be refused by the server.
func decodeAction(raw json.RawMessage) (engine.Action, error) {
	return engine.UnmarshalAction(raw)
}

// handleLeaderboard serves GET (top lists) and POST (submit a win).
func (s *Server) handleLeaderboard(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		limit := 20
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 100 {
				limit = n
			}
		}
		top := s.store.Top(limit)
		out := map[string]any{
			"gold":   orEmpty(top[engine.TierGold]),
			"silver": orEmpty(top[engine.TierSilver]),
			"bronze": orEmpty(top[engine.TierBronze]),
		}
		writeJSON(w, http.StatusOK, out)
	case http.MethodPost:
		if !s.limits.allow(s.clientIP(r)) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "slow down"})
			return
		}
		var req submitRequest
		if err := decodeBody(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		sess, ok := s.store.Get(req.SessionID)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
			return
		}
		// A co-op table has no leaderboard by rule, not by accident (D-36), and the
		// solo route must not become the way around that either (F-30).
		if _, _, isRoom := s.store.roomFacts(sess); isRoom {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": ErrNotEligible.Error()})
			return
		}
		entry, rank, err := s.store.Submit(sess, req.Name)
		switch {
		case errors.Is(err, ErrBadName):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": ErrBadName.Error()})
		case errors.Is(err, ErrAlreadyClaimed):
			writeJSON(w, http.StatusConflict, map[string]string{"error": ErrAlreadyClaimed.Error()})
		case errors.Is(err, ErrNotEligible):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": ErrNotEligible.Error()})
		case err != nil:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not save the score"})
		default:
			writeJSON(w, http.StatusCreated, map[string]any{"entry": entry, "rank": rank})
		}
	default:
		methodNotAllowed(w, "GET, POST")
	}
}

func orEmpty(e []Entry) []Entry {
	if e == nil {
		return []Entry{}
	}
	return e
}

// The theme whitelist is read from the embedded registry, not hand-maintained: a
// set that appears in themes.json is valid by definition (the registry is built
// from the art on disk), so adding a set needs no Go change and the two cannot
// drift apart.
var (
	themeIDsOnce sync.Once
	themeIDs     []string
)

// registryThemeIDs reads the registry that this server actually serves: the
// on-disk file when -web is set (a dev run may regenerate it), the embedded copy
// otherwise. The caller gets a copy, so no handler can mutate the cache.
func (s *Server) registryThemeIDs() []string {
	if s.opts.WebDir != "" {
		if raw, err := os.ReadFile(filepath.Join(s.opts.WebDir, "data", "themes.json")); err == nil {
			if ids, ok := parseThemeIDs(raw); ok {
				return ids
			}
		}
		return s.embeddedThemeIDs()
	}
	return s.embeddedThemeIDs()
}

func (s *Server) embeddedThemeIDs() []string {
	themeIDsOnce.Do(func() {
		themeIDs = []string{"official"}
		raw, err := fs.ReadFile(webFS, "web/data/themes.json")
		if err != nil {
			return
		}
		if ids, ok := parseThemeIDs(raw); ok {
			themeIDs = ids
		}
	})
	return append([]string(nil), themeIDs...)
}

// parseThemeIDs pulls the ids out of a themes.json document.
func parseThemeIDs(raw []byte) ([]string, bool) {
	var doc struct {
		Themes []struct {
			ID string `json:"id"`
		} `json:"themes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, false
	}
	ids := make([]string, 0, len(doc.Themes))
	for _, t := range doc.Themes {
		if t.ID != "" {
			ids = append(ids, t.ID)
		}
	}
	if len(ids) == 0 {
		return nil, false
	}
	return ids, true
}

func (s *Server) themeOrDefault(theme string) string {
	theme = strings.ToLower(strings.TrimSpace(theme))
	for _, id := range s.registryThemeIDs() {
		if id == theme {
			return theme
		}
	}
	return "official"
}

func decodeBody(r *http.Request, v any) error {
	if r.Body == nil {
		return errors.New("missing body")
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errors.New("invalid JSON body")
	}
	// One value, and nothing after it: `{} {}` used to be accepted as `{}`.
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("invalid JSON body")
	}
	return nil
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
}

// clientIP extracts the rate-limiting key. Forwarded headers are only honoured
// when the operator says a trusted proxy sits in front (Options.TrustProxy);
// otherwise a LAN client could spoof X-Forwarded-For and dodge the limiter.
func (s *Server) clientIP(r *http.Request) string {
	if s.opts.TrustProxy {
		if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
			first := strings.TrimSpace(strings.Split(fwd, ",")[0])
			if first != "" {
				return first
			}
		}
		if real := strings.TrimSpace(r.Header.Get("X-Real-IP")); real != "" {
			return real
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// lessonFor resolves a create request's tutorial id. An unknown id is an error, not a
// silent fall back to a normal game: a player who asked for the lesson must not be dealt a
// random game and told it is one.
func (s *Server) lessonFor(id string) (tutorial.Lesson, bool, error) {
	if strings.TrimSpace(id) == "" {
		return tutorial.Lesson{}, false, nil
	}
	lesson, err := s.tutorials.Get(id)
	if err != nil {
		return tutorial.Lesson{}, false, err
	}
	return lesson, true, nil
}

// lessonSeats is the seat count a lesson was written for: 1 for an ordinary game.
func lessonSeats(l tutorial.Lesson, has bool) int {
	if has && l.Seats > 0 {
		return l.Seats
	}
	return 1
}

// tutorialPayloadFor builds the lesson block for a session, or nil for an ordinary game.
func (s *Server) tutorialPayloadFor(sess *Session) *tutorialPayload {
	id, step, left := s.store.lessonState(sess)
	if id == "" {
		return nil
	}
	lesson, err := s.tutorials.Get(id)
	if err != nil {
		return nil
	}
	// Chapters travel with the payload: the strip names the chapter the step belongs to, and the
	// browser must not hold a second copy of the lesson's shape to do it.
	tp := &tutorialPayload{
		ID: lesson.ID, Title: lesson.Title, Chapters: lesson.Chapters,
		Steps: lesson.Steps, Step: step, Left: left,
	}
	if step > 0 && step <= len(lesson.Steps) {
		st := lesson.Steps[step-1]
		tp.Chapter = st.Chapter
		tp.Focus = st.Focus
		tp.Cards = st.Cards
		tp.Expected = st.Expect
	}
	return tp
}

// noteLesson judges one accepted action against the step the session is on. It runs after the
// engine has accepted the action, so the comparison is against what actually happened rather
// than what the browser says it sent.
func (s *Server) noteLesson(sess *Session, act engine.Action) {
	id, step, left := s.store.lessonState(sess)
	if id == "" || left {
		return
	}
	lesson, err := s.tutorials.Get(id)
	if err != nil {
		return
	}
	if step >= len(lesson.Steps) {
		return
	}
	// A tour stop is not an action, so no action can "match" it. But a player who ignores the tour and
	// plays a card has still LEFT the script — the engine took the move, so the strip must let go
	// rather than sit on a step that can never be satisfied. Ignoring the action entirely (the first
	// version of this guard) desynchronised the lesson: the play landed, the strip stayed on step 1,
	// and the next move was judged against a hand that no longer existed.
	if k := lesson.Steps[step].Kind; k == "tour" || k == "watch" {
		s.store.setLessonState(sess, step, true)
		return
	}
	if tutorial.Matches(lesson.Steps[step], act) {
		s.store.setLessonState(sess, step+1, false)
		return
	}
	// Not a failure: the script lets go and the game continues (PLAN-TUTORIAL.md §1).
	s.store.setLessonState(sess, step, true)
}

// handleTutorials lists the lessons the menu offers. It is a GET with no session, like the
// health and leaderboard routes: nothing about it depends on who is asking.
func (s *Server) handleTutorials(w http.ResponseWriter, r *http.Request) {
	out := make([]lessonPayload, 0, 4)
	for _, l := range s.tutorials.All() {
		out = append(out, lessonPayload{ID: l.ID, Title: l.Title, Blurb: l.Blurb, Seats: l.Seats, Steps: l.Steps})
	}
	writeJSON(w, http.StatusOK, map[string]any{"lessons": out})
}

// ---------------------------------------------------------------- accounts (ADR-016)

// handleAuthStart, handleAuthCallback and handleAuthSignOut are one line each on purpose: the
// flow lives in auth.go, and the router should not know how OAuth works.
func (s *Server) handleAuthStart(w http.ResponseWriter, r *http.Request) { s.auth.HandleStart(w, r) }
func (s *Server) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	s.auth.HandleCallback(w, r)
}
func (s *Server) handleAuthSignOut(w http.ResponseWriter, r *http.Request) {
	s.auth.HandleSignOut(w, r)
}

// handleMe is the one question the client asks about identity. It answers even when accounts are
// off, so the browser can decide whether to draw a door at all.
//
// POST renames: the display name is the player's, clamped to the layout limit and never taken from
// the provider again (ADR-016 item 7).
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	if !s.auth.Enabled() {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "signedIn": false})
		return
	}
	acct, signedIn := s.auth.Identity(r)
	switch r.Method {
	case http.MethodGet:
		if !signedIn {
			writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "signedIn": false})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled": true, "signedIn": true,
			"name": nameOf(acct), "avatar": acct.Avatar,
		})
	case http.MethodPost:
		if !signedIn {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
			return
		}
		var req struct {
			Name string `json:"name"`
		}
		if err := decodeBody(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		updated, err := s.auth.Rename(acct.Sub, req.Name)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		// The cookie carries the name, so it is re-issued: a stale header would read as a
		// rename that silently failed.
		s.auth.SetIdentity(w, r, updated)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": nameOf(updated)})
	default:
		methodNotAllowed(w, "GET, POST")
	}
}

// statsWire is the five-row record as the browser sees it: medals are numbers on the solo row and the
// string "-" everywhere else, because a zero there would read as "you had none" rather than "not counted
// here". Kept out of AccountStats deliberately -- that type is what accounts.json stores, and a dash in
// the file is a file the loader cannot read.
type statsWireRow struct {
	Games  int `json:"games"`
	Wins   int `json:"wins"`
	Losses int `json:"losses"`
	Gold   any `json:"gold"`
	Silver any `json:"silver"`
	Bronze any `json:"bronze"`
}

type statsWireRows struct {
	Solo  statsWireRow `json:"solo"`
	TwoP  statsWireRow `json:"twoP"`
	Three statsWireRow `json:"threeP"`
	Four  statsWireRow `json:"fourP"`
	Other statsWireRow `json:"other"`
}

func statsWire(a AccountStats) statsWireRows {
	dash := func(r StatRow) statsWireRow {
		return statsWireRow{Games: r.Games, Wins: r.Wins, Losses: r.Losses, Gold: "-", Silver: "-", Bronze: "-"}
	}
	return statsWireRows{
		Solo:  statsWireRow{Games: a.Solo.Games, Wins: a.Solo.Wins, Losses: a.Solo.Losses, Gold: a.Solo.Gold, Silver: a.Solo.Silver, Bronze: a.Solo.Bronze},
		TwoP:  dash(a.TwoP),
		Three: dash(a.Three),
		Four:  dash(a.Four),
		Other: dash(a.Other),
	}
}

func (s *Server) handleAccountStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if !s.auth.Enabled() {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	acct, signedIn := s.auth.Identity(r)
	if !signedIn {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
		return
	}
	stats, _ := s.auth.Stats(acct.Sub)
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "stats": statsWire(stats)})
}
