package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"regicide/engine"
	"regicide/replay"
)

// These tests drive `recordFinishedRun`, the one function both writers call. Three reviewers found the
// previous versions were stubs -- empty bodies and assertions on values the test had just built -- so the
// phase's attribution rules were never exercised. Each test here fails if the behaviour it names is
// removed; the LANE-REPORT records the break-and-restore proof.

// coopSession builds a finished co-op session with one seat per entry: "sub" for a signed-in present
// player, "left" for a seat whose player left, "bot" for a bot-held seat, "" for a guest.
func coopSession(t *testing.T, srv *Server, phase engine.Phase, seats ...string) *Session {
	t.Helper()
	g := engine.NewGame(engine.SetupOptions{
		Seed: "STATS-TEST", SeedRandom: true, Theme: "official",
		Rules: engine.DefaultRules(), NumPlayers: len(seats),
	}, engine.NewSeededRand("STATS-TEST"))
	g.Phase = phase
	now := srv.store.now()
	sess := &Session{ID: newID(), Game: g, CreatedAt: now, UpdatedAt: now, cache: map[string]cachedAction{}}
	room := &RoomInfo{Code: "TEST1", Seats: []RoomSeat{}}
	for i, who := range seats {
		seat := RoomSeat{Seat: i, Name: who}
		switch who {
		case "left":
			seat.Left = true
		case "bot":
			seat.Bot = true
		default:
			seat.AccountSub = who
		}
		room.Seats = append(room.Seats, seat)
	}
	sess.Room = room
	return sess
}

func accountRow(t *testing.T, srv *Server, sub, row string) StatRow {
	t.Helper()
	stats, ok := srv.auth.Stats(sub)
	if !ok {
		t.Fatalf("no account %q", sub)
	}
	switch row {
	case "solo":
		return stats.Solo
	case "twoP":
		return stats.TwoP
	case "threeP":
		return stats.Three
	case "fourP":
		return stats.Four
	}
	return stats.Other
}

func mustAccount(t *testing.T, srv *Server, sub string) {
	t.Helper()
	if _, err := srv.auth.Upsert(sub, sub, ""); err != nil {
		t.Fatalf("Upsert(%q): %v", sub, err)
	}
}

func TestCoopSeatTakesTableResult(t *testing.T) {
	srv, _ := newFakeAuth(t)
	mustAccount(t, srv, "alice")
	mustAccount(t, srv, "bob")
	sess := coopSession(t, srv, engine.Won, "alice", "bob")
	srv.store.recordStats(sess, srv.store.recordFinishedRun(sess, sess.Game))
	for _, sub := range []string{"alice", "bob"} {
		row := accountRow(t, srv, sub, "twoP")
		if row.Games != 1 || row.Wins != 1 || row.Losses != 0 {
			t.Fatalf("%s: twoP row = %+v, want 1 game won", sub, row)
		}
	}
}

func TestCoopSeatThatLeftIsLoss(t *testing.T) {
	srv, _ := newFakeAuth(t)
	mustAccount(t, srv, "alice")
	mustAccount(t, srv, "carol")
	sess := coopSession(t, srv, engine.Won, "alice", "left")
	sess.Room.Seats[1].AccountSub = "carol" // left, but still signed in when it happened
	srv.store.recordStats(sess, srv.store.recordFinishedRun(sess, sess.Game))
	if row := accountRow(t, srv, "alice", "twoP"); row.Wins != 1 {
		t.Fatalf("present seat = %+v, want a win", row)
	}
	if row := accountRow(t, srv, "carol", "twoP"); row.Games != 1 || row.Losses != 1 || row.Wins != 0 {
		t.Fatalf("seat that left = %+v, want a loss", row)
	}
}

func TestCoopSeatHeldByBotIsLoss(t *testing.T) {
	srv, _ := newFakeAuth(t)
	mustAccount(t, srv, "alice")
	mustAccount(t, srv, "dave")
	sess := coopSession(t, srv, engine.Won, "alice", "bot")
	sess.Room.Seats[1].AccountSub = "dave" // logged out, bot took the chair
	srv.store.recordStats(sess, srv.store.recordFinishedRun(sess, sess.Game))
	if row := accountRow(t, srv, "dave", "twoP"); row.Games != 1 || row.Losses != 1 {
		t.Fatalf("bot-held seat = %+v, want a loss", row)
	}
}

func TestCoopFourSeatsEachCounted(t *testing.T) {
	srv, _ := newFakeAuth(t)
	subs := []string{"p1", "p2", "p3", "p4"}
	for _, s := range subs {
		mustAccount(t, srv, s)
	}
	sess := coopSession(t, srv, engine.Lost, subs...)
	srv.store.recordStats(sess, srv.store.recordFinishedRun(sess, sess.Game))
	for _, s := range subs {
		row := accountRow(t, srv, s, "fourP")
		if row.Games != 1 || row.Losses != 1 {
			t.Fatalf("%s: fourP row = %+v, want one loss", s, row)
		}
	}
}

func TestNonSoloMedalsRenderAsDash(t *testing.T) {
	stats := AccountStats{}
	stats.TwoP.Wins = 1
	stats.TwoP.Games = 1
	// The dash belongs to the wire, not to accounts.json: the loader reads ints, so a file written with
	// "gold":"-" cannot be read back and the server refuses to start.
	raw, err := json.Marshal(statsWire(stats))
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]map[string]any
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"gold", "silver", "bronze"} {
		if back["twoP"][col] != "-" {
			t.Fatalf("twoP.%s = %v, want \"-\" (a client must not read it as a medal)", col, back["twoP"][col])
		}
	}
	if _, ok := back["twoP"]["wins"].(float64); !ok {
		t.Fatalf("twoP.wins = %v, want a number", back["twoP"]["wins"])
	}
}

func TestSoloMedalsStillNumeric(t *testing.T) {
	stats := AccountStats{}
	stats.Solo.Games = 1
	stats.Solo.Wins = 1
	stats.Solo.Gold = 1
	// The wire type, not the file type: a regression that dashed the solo row on /api/account/stats would
	// otherwise pass, because the file type no longer knows about dashes at all.
	raw, _ := json.Marshal(statsWire(stats))
	var back map[string]map[string]any
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back["solo"]["gold"] != float64(1) {
		t.Fatalf("solo.gold = %v, want 1", back["solo"]["gold"])
	}
}

// A chosen seed records nothing, through the recorder itself rather than through a flag the test set.
func TestStatsChosenSeedRecordsNothing(t *testing.T) {
	srv, _ := newFakeAuth(t)
	mustAccount(t, srv, "alice")
	sess := coopSession(t, srv, engine.Won, "alice", "bob")
	sess.Room = nil
	sess.AccountSub = "alice"
	sess.Game.SeedRandom = false // a typed seed
	sess.Game.Phase = engine.Won
	srv.store.recordStats(sess, srv.store.recordFinishedRun(sess, sess.Game))
	if row := accountRow(t, srv, "alice", "solo"); row.Games != 0 {
		t.Fatalf("a chosen seed recorded %+v", row)
	}
}

// The invariant must hold on a row the recorder produced, not on a literal the test built.
func TestStatsInvariant(t *testing.T) {
	srv, _ := newFakeAuth(t)
	mustAccount(t, srv, "alice")
	for i, phase := range []engine.Phase{engine.Won, engine.Lost, engine.Won} {
		sess := coopSession(t, srv, phase, "alice", "bob")
		sess.RunID = int64(1000 + i)
		sess.Room = nil
		sess.AccountSub = "alice"
		sess.Game.SeedRandom = true
		srv.store.recordStats(sess, srv.store.recordFinishedRun(sess, sess.Game))
	}
	row := accountRow(t, srv, "alice", "solo")
	if row.Games != 3 || row.Games != row.Wins+row.Losses {
		t.Fatalf("solo row = %+v, want games == wins + losses", row)
	}
}

// Exactly-once: the same run counted twice is still one game, because the account remembers the run id.
func TestStatsIdempotent(t *testing.T) {
	srv, _ := newFakeAuth(t)
	mustAccount(t, srv, "alice")
	sess := coopSession(t, srv, engine.Won, "alice", "bob")
	sess.Room = nil
	sess.AccountSub = "alice"
	sess.Game.SeedRandom = true
	sess.RunID = 4242
	srv.store.recordStats(sess, srv.store.recordFinishedRun(sess, sess.Game))
	// A crash-and-retry presents the same run again.
	sess.Counted = false
	srv.store.recordStats(sess, srv.store.recordFinishedRun(sess, sess.Game))
	if row := accountRow(t, srv, "alice", "solo"); row.Games != 1 {
		t.Fatalf("the same run counted twice: %+v", row)
	}
	// A new deal is a new run.
	sess.Counted = false
	sess.RunID = 4243
	srv.store.recordStats(sess, srv.store.recordFinishedRun(sess, sess.Game))
	if row := accountRow(t, srv, "alice", "solo"); row.Games != 2 {
		t.Fatalf("a second run was not counted: %+v", row)
	}
}

func TestStatsBindAtCreation(t *testing.T) {
	srv := newTestServer(t)
	sess, err := srv.store.Create("", "official", engine.DefaultRules())
	if err != nil {
		t.Fatal(err)
	}
	if sess.AccountSub != "" {
		t.Fatalf("guest session bound: %s", sess.AccountSub)
	}
}

// A room's first deal is a run too. It used to carry no id, so the account could not tell a retry from a
// new game: the co-op half of "exactly once" was really "at most once per account".
func TestRoomStartAssignsARunID(t *testing.T) {
	srv := newTestServer(t)
	store := srv.store
	// The session writer is asynchronous; drain it before the temp dir is removed or the cleanup races
	// the last write ("directory not empty").
	t.Cleanup(func() { cleanupBounded(t, "flush writes", srv.FlushWrites) })
	sess, _, _, err := store.CreateRoom("simple", engine.DefaultRules(), false, "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, _, err := store.JoinRoom(sess); err != nil {
			t.Fatal(err)
		}
	}
	sess.mu.Lock()
	for i := range sess.Room.Seats {
		sess.Room.Seats[i].Ready = true
	}
	// No bots: a bot loop keeps writing after the test returns, and the temp dir cleanup then loses a
	// race with it ("directory not empty"), which made this test flaky.
	sess.Room.BotFill = false
	seq := sess.Seq
	sess.mu.Unlock()
	if err := store.Start(sess, 0, seq); err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	first := sess.RunID
	counted := sess.Counted
	sess.mu.Unlock()
	if first == 0 {
		t.Fatal("a dealt room carries no run id: a retry would count the same game twice")
	}
	if counted {
		t.Fatal("a fresh deal starts already counted")
	}

	// A rematch is a new run, never the old id — and the id is minted by the deal, so it is
	// Start that hands out the second one (D-102: /again deals nothing).
	seqOf := func() int {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		return sess.Seq
	}
	sess.mu.Lock()
	sess.Game.Phase = engine.Lost
	sess.mu.Unlock()
	if err := store.PlayAgain(sess, 0, seqOf()); err != nil {
		t.Fatalf("play again: %v", err)
	}
	sess.mu.Lock()
	waiting := sess.RunID
	sess.mu.Unlock()
	if waiting != first {
		t.Fatalf("the rematch lobby minted run id %d before any game was dealt", waiting)
	}
	if err := store.Start(sess, 0, seqOf()); err != nil {
		t.Fatalf("start the rematch: %v", err)
	}
	sess.mu.Lock()
	second := sess.RunID
	sess.mu.Unlock()
	if second == first {
		t.Fatalf("re-deal reused run id %d", first)
	}
}

// Medals are solo-row only and wins only. Both halves were unverified: the old tests built a StatRow and
// asserted what they had just built, so deleting the rule left them green.
func TestMedalsOnlyOnASoloWin(t *testing.T) {
	srv, _ := newFakeAuth(t)
	mustAccount(t, srv, "alice")

	// A loss carries no medal, whatever the caller claims.
	if err := srv.auth.RecordStats("alice", "solo", false, 2, 9001); err != nil {
		t.Fatal(err)
	}
	if row := accountRow(t, srv, "alice", "solo"); row.Gold+row.Silver+row.Bronze != 0 {
		t.Fatalf("a loss minted a medal: %+v", row)
	}
	// A co-op win carries none either.
	if err := srv.auth.RecordStats("alice", "twoP", true, 1, 9002); err != nil {
		t.Fatal(err)
	}
	if row := accountRow(t, srv, "alice", "twoP"); row.Gold+row.Silver+row.Bronze != 0 {
		t.Fatalf("a co-op win minted a medal: %+v", row)
	}
	// A solo win does.
	if err := srv.auth.RecordStats("alice", "solo", true, 1, 9003); err != nil {
		t.Fatal(err)
	}
	if row := accountRow(t, srv, "alice", "solo"); row.Silver != 1 {
		t.Fatalf("a one-Jester solo win did not mint a silver: %+v", row)
	}
}

// A restart must not re-issue run ids an account has already recorded. The counter is seeded from the
// clock for exactly that reason, and a counter that restarted at 1 would still satisfy every other test.
func TestRunCounterSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	first, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if first.runCounter < 1_000_000_000 {
		t.Fatalf("run counter starts at %d: a restart would hand out ids accounts have already seen", first.runCounter)
	}
	sess, err := first.Create("", "official", engine.DefaultRules())
	if err != nil {
		t.Fatal(err)
	}
	first.runMu.Lock()
	used := first.runCounter
	first.runMu.Unlock()
	if sess.RunID != used || sess.RunID < 1_000_000_000 {
		t.Fatalf("session run id %d, counter %d", sess.RunID, used)
	}
	// Reload: the second store must not start below the id already handed out.
	second, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second.runCounter <= sess.RunID {
		t.Fatalf("after a restart the counter is %d, at or below the id %d already recorded", second.runCounter, sess.RunID)
	}
}

// A guest who takes over a bot-held or left seat must not leave the previous owner's account attached:
// the seat changed hands, so the departed player's result is theirs to keep and the new one's is theirs.
func TestSeatTakeoverClearsThePreviousAccount(t *testing.T) {
	srv := newTestServer(t)
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, _, err := srv.store.JoinRoom(sess); err != nil {
			t.Fatal(err)
		}
	}
	sess.mu.Lock()
	for i := range sess.Room.Seats {
		sess.Room.Seats[i].Ready = true
	}
	seq := sess.Seq
	sess.mu.Unlock()
	if err := srv.store.Start(sess, 0, seq); err != nil {
		t.Fatal(err)
	}

	// The player in seat 1 goes away and a bot takes the chair; the account stays on file until now.
	srv.store.SetSeatAccount(sess, 1, "ghost")
	sess.mu.Lock()
	sess.Room.Seats[1].Left = true
	sess.mu.Unlock()
	if _, _, err := srv.store.JoinRoom(sess); err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	sub := sess.Room.Seats[1].AccountSub
	left := sess.Room.Seats[1].Left
	sess.mu.Unlock()
	if left {
		t.Fatal("the seat is still marked as left after somebody joined it")
	}
	if sub != "" {
		t.Fatalf("the new owner inherited account %q: a guest's guest win would be credited to the player who left", sub)
	}
}

// The positive half of "a run counts only if you signed in before the game starts": a signed-in creation
// binds the account at the moment of creation, so the run is counted from then on.
func TestSignedInCreationBindsTheAccount(t *testing.T) {
	srv, ts := newFakeAuth(t)
	cookies := signIn(t, ts)
	body := strings.NewReader(`{"theme":"official","seed":"BIND-AT-CREATE"}`)
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/sessions", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("create: %d %s", resp.StatusCode, raw)
	}
	var out struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	sess, ok := srv.store.Get(out.SessionID)
	if !ok {
		t.Fatalf("Get(%s): no session", out.SessionID)
	}
	if sess.AccountSub == "" {
		t.Fatal("a signed-in creation did not bind the run to the account, so it could never be counted")
	}
}

// A chair taken over after the deal is not the new occupant's run: the run counts for an account signed in
// before the game started, or for nobody. Binding on every join re-opened mid-run adoption through the
// back door, so both halves are pinned here.
func TestJoinBindsOnlyBeforeTheDeal(t *testing.T) {
	srv, ts := newFakeAuth(t)
	cookies := signIn(t, ts)
	post := func(path, body string) (*http.Response, map[string]any) {
		req, err := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp, out
	}

	resp, out := post("/api/rooms", `{"theme":"simple"}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %v", resp.StatusCode, out)
	}
	code, _ := out["code"].(string)
	// The host is bound in the lobby, before any deal: that is the rule working.
	sess, ok := srv.store.ByCode(code)
	if !ok {
		t.Fatalf("room %s is not on file", code)
	}
	sess.mu.Lock()
	hostSub := sess.Room.Seats[0].AccountSub
	sess.mu.Unlock()
	if hostSub == "" {
		t.Fatal("a signed-in host was not bound in the lobby, so the host's own run could never count")
	}

	// Deal the table, then have a second signed-in player take a chair.
	if _, _, err := srv.store.JoinRoom(sess); err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	for i := range sess.Room.Seats {
		sess.Room.Seats[i].Ready = true
	}
	seq := sess.Seq
	sess.mu.Unlock()
	if err := srv.store.Start(sess, 0, seq); err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	// Bot AND left: reconcile wants a loop, and the join takes the seat over.
	sess.Room.Seats[1].Bot = true
	sess.Room.Seats[1].Left = true
	sess.Room.Seats[1].AccountSub = ""
	sess.mu.Unlock()
	resp, out = post("/api/rooms/"+code+"/join", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mid-game join: %d %v", resp.StatusCode, out)
	}
	seat := int(out["seat"].(float64))
	sess.mu.Lock()
	sub := sess.Room.Seats[seat].AccountSub
	sess.mu.Unlock()
	if sub != "" {
		t.Fatalf("a chair taken after the deal bound account %q: that is mid-run adoption", sub)
	}
}

// The action route must never adopt a seat. A guest deals the table, then signs in and acts: the run
// belongs to nobody, because it started before that account existed.
func TestRoomActionNeverBindsASeat(t *testing.T) {
	srv, ts := newFakeAuth(t)
	resp, err := http.Post(ts.URL+"/api/rooms", "application/json", strings.NewReader(`{"theme":"simple"}`))
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Code  string `json:"code"`
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	sess, ok := srv.store.ByCode(created.Code)
	if !ok {
		t.Fatal("room missing")
	}
	if _, _, err := srv.store.JoinRoom(sess); err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	for i := range sess.Room.Seats {
		sess.Room.Seats[i].Ready = true
	}
	seq := sess.Seq
	sess.mu.Unlock()
	if err := srv.store.Start(sess, 0, seq); err != nil {
		t.Fatal(err)
	}

	// Now sign in and act from seat 0 with its token.
	cookies := signIn(t, ts)
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/rooms/"+created.Code+"/actions",
		strings.NewReader(`{"action":{"type":"yield"},"expectedSeq":`+strconv.Itoa(sess.Seq)+`}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Regicide-Seat", "0:"+created.Token)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	if r, err := http.DefaultClient.Do(req); err != nil {
		t.Fatalf("action: %v", err)
	} else if r.StatusCode >= 400 {
		raw, _ := io.ReadAll(r.Body)
		r.Body.Close()
		t.Fatalf("action: %d %s", r.StatusCode, raw)
	} else {
		r.Body.Close()
	}
	sess.mu.Lock()
	seatSub := sess.Room.Seats[0].AccountSub
	sess.mu.Unlock()
	if seatSub != "" {
		t.Fatalf("an action bound account %q to a seat dealt before it: that is mid-run adoption", seatSub)
	}
}

// The hall's cap mark is decided at submit: a run entered while signed in carries it, a guest run does
// not. It is a mark, not a rank -- the board stays open to everyone (ADR-016).
func TestHallEntryMarksSignedInRuns(t *testing.T) {
	srv := newTestServer(t)
	won := func(sub string) Entry {
		sess := wonSession(t, srv, 0)
		sess.AccountSub = sub
		e, _, err := srv.store.Submit(sess, "Player")
		if err != nil {
			t.Fatalf("submit (sub %q): %v", sub, err)
		}
		return e
	}
	if e := won("acct-1"); !e.Account {
		t.Fatal("a signed-in win entered the hall without its cap mark")
	}
	if e := won(""); e.Account {
		t.Fatal("a guest win was marked as signed in")
	}
}

// The idempotency memory is bounded: a table that plays a hundred games must not write a hundred ids it
// can never be asked about again.
func TestCountedRunsIsBounded(t *testing.T) {
	srv, _ := newFakeAuth(t)
	mustAccount(t, srv, "alice")
	for i := 0; i < maxCountedRuns+40; i++ {
		if err := srv.auth.RecordStats("alice", "solo", true, 0, int64(10_000+i)); err != nil {
			t.Fatal(err)
		}
	}
	stats, _ := srv.auth.Stats("alice")
	if stats.Solo.Games != maxCountedRuns+40 {
		t.Fatalf("games = %d, want every run counted", stats.Solo.Games)
	}
	srv.auth.mu.Lock()
	n := len(srv.auth.accounts["alice"].CountedRuns)
	srv.auth.mu.Unlock()
	if n > maxCountedRuns {
		t.Fatalf("CountedRuns holds %d ids, over the %d bound", n, maxCountedRuns)
	}
	// The most recent run is still deduped, which is the whole point of keeping them.
	if err := srv.auth.RecordStats("alice", "solo", true, 0, int64(10_000+maxCountedRuns+39)); err != nil {
		t.Fatal(err)
	}
	stats, _ = srv.auth.Stats("alice")
	if stats.Solo.Games != maxCountedRuns+40 {
		t.Fatalf("a repeated run was counted twice: games = %d", stats.Solo.Games)
	}
}

// A saved account must be readable again: accounts.json is written by one code path and parsed by
// another, and the dash rendering once leaked into the file, which made every restart after the first
// finished run fail with "accounts.json is not readable".
func TestAccountsFileRoundTrips(t *testing.T) {
	dir := t.TempDir()
	a, err := NewAuth(AuthConfig{Fake: true, Insecure: true}, dir, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Upsert("sub-1", "Kevin", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordStats("sub-1", "twoP", true, 0, 1234); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewAuth(AuthConfig{Fake: true, Insecure: true}, dir, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("accounts.json did not survive a restart: %v", err)
	}
	// Parsing is not enough: a tag mismatch that silently zeroed the record would still load cleanly.
	back, ok := reopened.Stats("sub-1")
	if !ok {
		t.Fatal("the account vanished on reload")
	}
	if back.TwoP.Games != 1 || back.TwoP.Wins != 1 || back.TwoP.Losses != 0 {
		t.Fatalf("the twoP row came back as %+v, want one win", back.TwoP)
	}
}

// A real room files under its player count. The gate compared the room's rules to DefaultRules() by
// struct equality, but every room forces SoloJester off -- so every co-op game went to "Other" and the
// two/three/four-player rows could never fill. This drives the room the way the handler creates it.
func TestRealRoomFilesUnderItsPlayerCount(t *testing.T) {
	srv, _ := newFakeAuth(t)
	for _, tc := range []struct {
		seats int
		row   string
	}{{2, "twoP"}, {3, "threeP"}, {4, "fourP"}} {
		// Exactly what the room handler does: a table has no solo Jester, so rooms always carry
		// SoloJester off. A raw comparison against DefaultRules() therefore filed every room as "other".
		rules := engine.DefaultRules()
		rules.SoloJester = false
		sess, _, _, err := srv.store.CreateRoom("simple", rules, false, "")
		if err != nil {
			t.Fatal(err)
		}
		// The host already holds seat 0, so a table of N takes N-1 joins.
		for i := 0; i < tc.seats-1; i++ {
			if _, _, err := srv.store.JoinRoom(sess); err != nil {
				t.Fatal(err)
			}
		}
		sess.mu.Lock()
		for i := range sess.Room.Seats {
			sess.Room.Seats[i].Ready = true
			sess.Room.Seats[i].Bot = false
			sess.Room.Seats[i].AccountSub = "seat-" + strconv.Itoa(i) + "-" + tc.row
		}
		sess.Room.BotFill = false
		seq := sess.Seq
		sess.mu.Unlock()
		if err := srv.store.Start(sess, 0, seq); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < tc.seats; i++ {
			mustAccount(t, srv, "seat-"+strconv.Itoa(i)+"-"+tc.row)
		}
		sess.mu.Lock()
		sess.Game.Phase = engine.Won
		sess.Counted = false
		sess.mu.Unlock()
		srv.store.recordStats(sess, srv.store.recordFinishedRun(sess, sess.Game))
		row := accountRow(t, srv, "seat-0-"+tc.row, tc.row)
		if row.Games != 1 {
			t.Fatalf("%d-seat room filed seat 0 under %q (games %d), want %q", tc.seats, tc.row, row.Games, tc.row)
		}
		if other := accountRow(t, srv, "seat-0-"+tc.row, "other"); other.Games != 0 {
			t.Fatalf("%d-seat room also filed under 'other': %+v", tc.seats, other)
		}
	}
}

// A file already written by the broken build must still load. The dash can never be written again, but a
// server that refuses to start because of it is worse than one that reads the dash as "no medal".
func TestAMedalDashInTheFileIsSurvivable(t *testing.T) {
	dir := t.TempDir()
	poisoned := `{"schemaVersion":1,"accounts":{"sub-1":{"sub":"sub-1","name":"Kevin",` +
		`"stats":{"solo":{"games":2,"wins":1,"losses":1,"gold":1,"silver":0,"bronze":0},` +
		`"twoP":{"games":1,"wins":1,"losses":0,"gold":"-","silver":"-","bronze":"-"}},` +
		`"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"}}}`
	if err := os.WriteFile(filepath.Join(dir, "accounts.json"), []byte(poisoned), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := NewAuth(AuthConfig{Fake: true, Insecure: true}, dir, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("a file with a dashed medal stopped the server from starting: %v", err)
	}
	stats, ok := a.Stats("sub-1")
	if !ok {
		t.Fatal("the account was lost")
	}
	if stats.TwoP.Games != 1 || stats.TwoP.Wins != 1 {
		t.Fatalf("the dashed row came back as %+v, want the counts intact", stats.TwoP)
	}
	if stats.Solo.Gold != 1 {
		t.Fatalf("solo gold = %d, want 1", stats.Solo.Gold)
	}
}

// The recording must not happen while the table's own lock is held: RecordStats rewrites accounts.json
// with an fsync, and a signed-in player used to wait on the disk before their own move rendered. The
// shape is what is checked -- collect under the lock, write after it -- because the stall itself is
// timing, not a value.
func TestRecordingHappensOutsideTheSessionLock(t *testing.T) {
	// Apply returning means the records are written: a caller that forgot would leave the account short.
	srv, _ := newFakeAuth(t)
	mustAccount(t, srv, "alice")
	sess, err := srv.store.Create("BIND-TEST", "official", engine.DefaultRules())
	if err != nil {
		t.Fatal(err)
	}
	srv.store.BindCreatorAccount(sess, "alice", "Alice")
	sess.mu.Lock()
	sess.Game.Phase = engine.Won
	sess.Game.SeedRandom = true
	sess.RunID = 777001
	before := sess.Counted
	sess.mu.Unlock()
	if before {
		t.Fatal("a fresh deal starts already counted")
	}
	records := func() []statRecord {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		return srv.store.recordFinishedRun(sess, sess.Game)
	}()
	if len(records) != 1 {
		t.Fatalf("a finished solo run produced %d records, want 1", len(records))
	}
	// Nothing is written until the caller writes it.
	if row := accountRow(t, srv, "alice", "solo"); row.Games != 0 {
		t.Fatalf("a record was written under the session lock: %+v", row)
	}
	srv.store.recordStats(sess, records)
	if row := accountRow(t, srv, "alice", "solo"); row.Games != 1 || row.Wins != 1 {
		t.Fatalf("after the write the row is %+v, want one win", row)
	}
}

// A solo run with the Solo Jester switched off is not the shipped ruleset: ADR-016 files it as Other, and
// it cannot mint a medal. Normalising SoloJester for EVERY run (the room fix, over-applied) quietly made
// those runs standard solo.
func TestSoloWithSoloJesterOffIsOtherAndMedalLess(t *testing.T) {
	srv, _ := newFakeAuth(t)
	mustAccount(t, srv, "alice")
	sess := coopSession(t, srv, engine.Won, "alice")
	sess.Room = nil
	sess.AccountSub = "alice"
	rules := engine.DefaultRules()
	rules.SoloJester = false
	sess.Game.Rules = rules
	sess.Game.SeedRandom = true
	sess.Game.JestersUsed = 1
	sess.RunID = 880001
	srv.store.recordStats(sess, srv.store.recordFinishedRun(sess, sess.Game))
	if row := accountRow(t, srv, "alice", "solo"); row.Games != 0 {
		t.Fatalf("a non-standard solo run was filed as solo: %+v", row)
	}
	other := accountRow(t, srv, "alice", "other")
	if other.Games != 1 || other.Wins != 1 {
		t.Fatalf("other row = %+v, want the run filed there", other)
	}
	if other.Gold+other.Silver+other.Bronze != 0 {
		t.Fatalf("a non-standard run minted a medal: %+v", other)
	}
}

// A signed-in win enters the hall under the account's name, not the one typed into the sheet: the cap
// says it was played on an account, and that account's name is the one the player can edit in profile.
func TestSignedInHallEntryUsesTheAccountName(t *testing.T) {
	srv, _ := newFakeAuth(t)
	if _, err := srv.auth.Upsert("acct-9", "Real Name", ""); err != nil {
		t.Fatal(err)
	}
	sess := wonSession(t, srv, 0)
	sess.AccountSub = "acct-9"
	sess.AccountName = "Stale Name"
	entry, _, err := srv.store.Submit(sess, "Somebody Else")
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if entry.Name != "Real Name" {
		t.Fatalf("hall entry took the name %q; a signed-in run must use the account's", entry.Name)
	}
	if !entry.Account {
		t.Fatal("the entry lost its cap mark")
	}

	// A guest is unaffected: their typed name is still theirs, and still validated.
	guest := wonSession(t, srv, 0)
	if _, _, err := srv.store.Submit(guest, "Guest One"); err != nil {
		t.Fatalf("guest submit: %v", err)
	}
	if _, _, err := srv.store.Submit(wonSession(t, srv, 0), "x"); err == nil {
		t.Fatal("a one-character guest name was accepted")
	}
}

// The hall's account mark is the documented asset, served from our own origin. A glyph in a span would
// depend on an emoji font and on nothing in the repo, and ADR-016 names the file.
func TestAccountCapAssetIsServed(t *testing.T) {
	srv, _ := newFakeAuth(t)
	_ = srv
	path := filepath.Join("web", "img", "brand", "jester-cap.svg")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the account mark the hall renders is missing: %v", err)
	}
	if !strings.Contains(string(raw), "<svg") || !strings.Contains(string(raw), "aria-label") {
		t.Fatal("the cap asset is not a labelled SVG")
	}
	// The hall must reference that file, not a codepoint.
	app, err := os.ReadFile(filepath.Join("web", "app.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(app), "/img/brand/jester-cap.svg") {
		t.Fatal("app.js does not render the cap asset")
	}
	if strings.Contains(string(app), "🃏") {
		t.Fatal("app.js still renders the emoji cap")
	}
}

// A bot finishes a lesson, nothing else. A stray or stale POST used to be able to put one at a real
// table, which is how a player saw "a bot is playing this seat" appear over their own game.
func TestSoloBotIsRefusedOutsideALesson(t *testing.T) {
	srv, ts := newFakeAuth(t)
	resp, err := http.Post(ts.URL+"/api/sessions", "application/json", strings.NewReader(`{"theme":"official"}`))
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/sessions/"+created.SessionID+"/bot", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("a bot started on a plain run: %d, want 409", resp.StatusCode)
	}
	sess, ok := srv.store.Get(created.SessionID)
	if !ok {
		t.Fatal("session vanished")
	}
	sess.mu.Lock()
	running := sess.botRunning
	sess.mu.Unlock()
	if running {
		t.Fatal("the refused request started a bot loop anyway")
	}
}

// A lesson bot must not outlive the lesson it was watching. Left running it kept playing after "Keep
// playing", and after a Restart Run it played a fresh, hall-eligible game -- the takeover the /bot guard
// exists to prevent. Three transitions have to end it: finishing the lesson, re-dealing, deleting.
func TestLessonBotStopsWhenTheLessonEnds(t *testing.T) {
	srv, ts := newFakeAuth(t)
	lesson, err := srv.tutorials.Get("first-lesson")
	if err != nil {
		t.Fatal(err)
	}

	newLessonSession := func() *Session {
		resp, err := http.Post(ts.URL+"/api/sessions", "application/json",
			strings.NewReader(`{"theme":"official","tutorial":"first-lesson"}`))
		if err != nil {
			t.Fatal(err)
		}
		var created struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&created)
		resp.Body.Close()
		sess, ok := srv.store.Get(created.SessionID)
		if !ok {
			t.Fatalf("lesson session %q not found", created.SessionID)
		}
		return sess
	}
	botRunning := func(sess *Session) bool {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		return sess.botRunning
	}
	startBot := func(sess *Session) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/sessions/"+sess.ID+"/bot", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("bot start: %d", r.StatusCode)
		}
		if !botRunning(sess) {
			t.Fatal("the bot did not start on a lesson")
		}
	}

	// 1. Finishing the lesson hands the seat back and stops the bot. The route refuses until every step
	// has been matched, so the progress is moved to the end the way the replay would.
	sess := newLessonSession()
	startBot(sess)
	sess.mu.Lock()
	sess.LessonStep = len(lesson.Steps)
	sess.mu.Unlock()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/sessions/"+sess.ID+"/lesson/finish", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("lesson finish: %d", r.StatusCode)
	}
	if botRunning(sess) {
		t.Fatal("the bot kept playing after the lesson was handed over")
	}

	// The loop itself must be gone, not just the flag: a step already in flight can land after the stop
	// returns unless the stopper waited for the goroutine.
	loopExited := func(sess *Session) bool {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		return !sess.botRunning && sess.botDone == nil && sess.botStop == nil
	}

	// 2. A restart is a new deal and must not inherit the loop. Driven over HTTP, the way a player does it.
	sess = newLessonSession()
	startBot(sess)
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/api/sessions/"+sess.ID+"/restart",
		strings.NewReader(`{"theme":"official"}`))
	req.Header.Set("Content-Type", "application/json")
	r, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("restart: %d", r.StatusCode)
	}
	if !loopExited(sess) {
		t.Fatal("a restart kept the old bot loop")
	}

	// 3. Deleting the session stops it too, and the loop is gone before the drain runs.
	sess = newLessonSession()
	startBot(sess)
	req, _ = http.NewRequest(http.MethodDelete, ts.URL+"/api/sessions/"+sess.ID, nil)
	r, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if !loopExited(sess) {
		t.Fatal("a deleted session kept its bot loop")
	}
}

// StopSoloBot must WAIT for the loop, not just signal it: a bot step already in flight applies its action
// to whatever game is current when it finishes, and a hand-over does not bump the sequence the same way a
// seat-book write does. Signalling alone leaves that window open.
func TestStopSoloBotWaitsForTheLoop(t *testing.T) {
	srv := newTestServer(t)
	sess, err := srv.store.Create("", "official", engine.DefaultRules())
	if err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	sess.botStop = make(chan struct{})
	sess.botDone = make(chan struct{})
	sess.botRunning = true
	done := sess.botDone
	sess.mu.Unlock()

	go func() {
		time.Sleep(120 * time.Millisecond)
		close(done)
	}()

	started := time.Now()
	srv.store.StopSoloBot(sess)
	if elapsed := time.Since(started); elapsed < 80*time.Millisecond {
		t.Fatalf("StopSoloBot returned after %v, before the loop finished: a step in flight can still land", elapsed)
	}
	sess.mu.Lock()
	stillRunning := sess.botRunning
	sess.mu.Unlock()
	if stillRunning {
		t.Fatal("the stop left the loop marked running")
	}
}

// A /bot start that raced a hand-over, a re-deal or a delete must not arm a loop behind it. The start
// reads the epoch, the mutation bumps it, and the arm refuses -- otherwise a second tab's start lands in
// the stop-then-mutate window and the lesson bot plays the game the player took back.
func TestBotStartRacingAMutationIsRefused(t *testing.T) {
	srv, ts := newFakeAuth(t)
	resp, err := http.Post(ts.URL+"/api/sessions", "application/json",
		strings.NewReader(`{"theme":"official","tutorial":"first-lesson"}`))
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	sess, ok := srv.store.Get(created.SessionID)
	if !ok {
		t.Fatal("lesson session missing")
	}

	// The window: a start reads the epoch, then the mutation lands, then the arm happens.
	epoch := srv.store.BotEpoch(sess)
	srv.store.StopSoloBot(sess)
	sess.mu.Lock()
	sess.botEpoch++
	sess.mu.Unlock()
	if start, stop, _ := srv.store.StartSoloBot(sess, epoch); start || stop != nil {
		t.Fatal("a start that read a stale epoch armed a bot loop after the mutation")
	}
	// The same request without a mutation still works, so the refusal is about the epoch, not the route.
	epoch = srv.store.BotEpoch(sess)
	start, stop, _ := srv.store.StartSoloBot(sess, epoch)
	if !start || stop == nil {
		t.Fatal("a start with the current epoch was refused")
	}
	srv.store.StopSoloBot(sess)
}

// The hand-over bumps the sequence so a bot step computed before it is stale. That only helps if the page
// adopts the new sequence: the smoke below checks the client, and this checks the server half.
func TestLessonFinishBumpsTheSequence(t *testing.T) {
	srv, ts := newFakeAuth(t)
	resp, err := http.Post(ts.URL+"/api/sessions", "application/json",
		strings.NewReader(`{"theme":"official","tutorial":"first-lesson"}`))
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	sess, ok := srv.store.Get(created.SessionID)
	if !ok {
		t.Fatal("lesson session missing")
	}
	lesson, err := srv.tutorials.Get("first-lesson")
	if err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	sess.LessonStep = len(lesson.Steps)
	before := sess.Seq
	sess.mu.Unlock()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/sessions/"+sess.ID+"/lesson/finish", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Seq int `json:"seq"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("lesson finish: %d", r.StatusCode)
	}
	if body.Seq <= before {
		t.Fatalf("the hand-over did not bump the sequence: %d -> %d, so a bot step computed before it is not stale", before, body.Seq)
	}
}

// The arm and the eligibility check must happen under ONE lock, and the mutation must precede the stop.
// Two windows are covered here: a start that reads a stale lesson, and a start that lands between a stop
// and the mutation (which is why the hand-over now mutates first).
func TestBotArmIsAtomicWithTheHandOver(t *testing.T) {
	srv, ts := newFakeAuth(t)
	mk := func() *Session {
		resp, err := http.Post(ts.URL+"/api/sessions", "application/json",
			strings.NewReader(`{"theme":"official","tutorial":"first-lesson"}`))
		if err != nil {
			t.Fatal(err)
		}
		var created struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&created)
		resp.Body.Close()
		sess, ok := srv.store.Get(created.SessionID)
		if !ok {
			t.Fatal("lesson session missing")
		}
		return sess
	}
	botRunning := func(sess *Session) bool {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		return sess.botRunning
	}

	// Window 1: the start read the epoch, then the hand-over happened, then the arm.
	sess := mk()
	handedOver := sess
	epoch := srv.store.BotEpoch(sess)
	srv.store.HandOverLesson(sess)
	srv.store.StopSoloBot(sess)
	if start, stop, _ := srv.store.StartSoloBot(sess, epoch); start || stop != nil {
		t.Fatal("armed a bot behind a hand-over that had already run")
	}
	if botRunning(sess) {
		t.Fatal("a refused start left a loop running")
	}

	// Window 2: the start arms with the CURRENT epoch but there is no lesson any more. The eligibility is
	// checked under the same lock, so the guard cannot be stale.
	epoch = srv.store.BotEpoch(sess)
	if start, _, _ := srv.store.StartSoloBot(sess, epoch); start {
		t.Fatal("armed a bot on a session with no lesson")
	}

	// Window 3: a RE-DEAL keeps the lesson and bumps the epoch. An arm that read the old epoch must be
	// refused even though the session still qualifies -- that is the epoch's whole job.
	sess = mk()
	epoch = srv.store.BotEpoch(sess)
	if err := srv.store.RestartWithOpening(sess, "", "official", engine.DefaultRules(), JokerPick{}, nil, 1); err != nil {
		t.Fatalf("restart: %v", err)
	}
	sess.mu.Lock()
	stillALesson := sess.Tutorial != ""
	sess.mu.Unlock()
	if !stillALesson {
		t.Fatal("this fixture needs the re-deal to keep the lesson")
	}
	if start, stop, _ := srv.store.StartSoloBot(sess, epoch); start || stop != nil {
		t.Fatal("armed a bot with an epoch from before the re-deal")
	}

	// And the hand-over's own route refuses afterwards rather than arming through the handler.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/sessions/"+handedOver.ID+"/bot", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("POST /bot after the hand-over: %d, want 409", r.StatusCode)
	}
}

// A deleted session must not be arm-able. Clearing the session's lesson in the same mutation as the epoch
// and marking it dead is what closes this: without it a start that read the NEW epoch still found a
// lesson attached and armed a loop on a session whose files were being removed.
func TestDeletedSessionCannotArmABot(t *testing.T) {
	srv, ts := newFakeAuth(t)
	resp, err := http.Post(ts.URL+"/api/sessions", "application/json",
		strings.NewReader(`{"theme":"official","tutorial":"first-lesson"}`))
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	sess, ok := srv.store.Get(created.SessionID)
	if !ok {
		t.Fatal("lesson session missing")
	}
	sess.mu.Lock()
	seqBefore := sess.Seq
	sess.mu.Unlock()
	srv.store.Delete(sess.ID)

	sess.mu.Lock()
	epoch, tutorial, seqAfter := sess.botEpoch, sess.Tutorial, sess.Seq
	sess.mu.Unlock()
	if seqAfter <= seqBefore {
		t.Fatalf("delete left the sequence at %d (was %d): a bot step already in flight would be applied", seqAfter, seqBefore)
	}
	if tutorial != "" {
		t.Fatal("a deleted session still carries its lesson, so a start could arm on it")
	}
	// The lesson being gone is not enough on its own: put a script back and require the DELETED clause to
	// refuse the arm. Without this, removing `sess.deleted` from StartSoloBot leaves the test green.
	sess.mu.Lock()
	sess.Tutorial = "first-lesson"
	sess.mu.Unlock()
	if start, stop, _ := srv.store.StartSoloBot(sess, epoch); start || stop != nil {
		t.Fatal("a bot was armed on a deleted session with the current epoch and a lesson attached")
	}
}

// The arm hands back its OWN pair of channels. goStartBot used to re-read sess.botDone in a second lock,
// so a launch that was already retired could pick up a successor's done channel -- and that successor's
// StopSoloBot then waited on a channel somebody else had closed, returning before its loop stopped.
// retireArm ends an arm whose loop was never launched, without StopSoloBot's two-second wait: nothing
// will close the done channel because no loop exists. Tests only.
func retireArm(sess *Session) {
	sess.mu.Lock()
	if sess.botStop != nil {
		close(sess.botStop)
		sess.botStop = nil
	}
	sess.botDone = nil
	sess.botRunning = false
	sess.mu.Unlock()
}

func TestArmHandsBackItsOwnChannels(t *testing.T) {
	srv := newTestServer(t)
	sess, err := srv.store.Create("", "official", engine.DefaultRules())
	if err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	sess.Tutorial = "first-lesson"
	sess.mu.Unlock()
	epoch := srv.store.BotEpoch(sess)

	start, stop1, done1 := srv.store.StartSoloBot(sess, epoch)
	if !start || stop1 == nil || done1 == nil {
		t.Fatal("the arm did not return its channels")
	}
	// Retire it, then arm a successor: the successor's channels must be different objects, and the first
	// arm's channels must be the ones its own loop would have closed.
	retireArm(sess)
	if start, _, _ := srv.store.StartSoloBot(sess, epoch); !start {
		t.Fatal("a second arm was refused after a clean stop")
	}
	_, stop2, done2 := srv.store.StartSoloBot(sess, epoch)
	if stop2 != nil {
		// Already running: the call reports the current pair, which must be the successor's.
		if stop2 == stop1 || done2 == done1 {
			t.Fatal("a later arm handed back the retired channels")
		}
	}
	retireArm(sess)
}

// The launch must carry the channels of ITS arm. The bug was that goStartBot re-read sess.botDone in a
// second lock: a retired launch then grabbed the successor's done channel, closed it early, and the
// successor's own StopSoloBot waited on an already-closed channel -- returning while the loop ran, and
// letting the loop's own close panic. This test drives exactly that interleaving.
func TestRetiredLaunchDoesNotStealTheSuccessorsChannels(t *testing.T) {
	srv := newTestServer(t)
	sess, err := srv.store.Create("", "official", engine.DefaultRules())
	if err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	sess.Tutorial = "first-lesson"
	sess.mu.Unlock()
	epoch := srv.store.BotEpoch(sess)

	start, stopA, doneA := srv.store.StartSoloBot(sess, epoch)
	if !start {
		t.Fatal("the first arm was refused")
	}
	retireArm(sess)                                         // retire A
	startB, _, doneB := srv.store.StartSoloBot(sess, epoch) // arm B
	if !startB || doneB == doneA {
		t.Fatal("the successor did not get its own channels")
	}
	goStartBot(srv.store, sess, true, stopA, doneA) // A's launch arrives late

	time.Sleep(150 * time.Millisecond)
	sess.mu.Lock()
	stillB := sess.botDone == doneB
	sess.mu.Unlock()
	if !stillB {
		t.Fatal("a retired launch closed the successor's done channel")
	}

	// The stop still sees B's own channel, not one a stray launch closed early. The wait is bounded, so
	// the assertion is about which channel is held, not about the goroutine being gone.
	retireArm(sess)
}

// JoinRoom and TakeSeat reconcile bots while holding sess.mu, so the launch there must not take it again.
// This is a hang, not a wrong value: the test fails by timing out rather than by an assertion.
func TestJoinWithABotSeatDoesNotDeadlock(t *testing.T) {
	// Its own server, with no StopBots/FlushWrites cleanup: on the failing path the wedged goroutine
	// still holds sess.mu, and a cleanup that takes it would hide the failure behind a package timeout.
	srv, err := New(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sess, _, _, err2 := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "")
	if err2 != nil {
		t.Fatal(err2)
	}
	// A three-seat table: the host plus two joins. Seat 1 is then abandoned and seat 2 is held by a bot,
	// so taking seat 1 over reconciles a loop -- while JoinRoom still holds sess.mu. A launch that takes
	// that lock again wedges the room on itself.
	for i := 0; i < 2; i++ {
		if _, _, err := srv.store.JoinRoom(sess); err != nil {
			t.Fatal(err)
		}
	}
	sess.mu.Lock()
	for i := range sess.Room.Seats {
		sess.Room.Seats[i].Ready = true
	}
	seq := sess.Seq
	sess.mu.Unlock()
	if err := srv.store.Start(sess, 0, seq); err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	sess.Room.Seats[1].Left = true
	sess.Room.Seats[1].AccountSub = ""
	sess.Room.Seats[2].Bot = true
	sess.mu.Unlock()
	// Pretend the process just started: no loop running, a bot seat to reconcile.
	srv.store.StopBots()

	done := make(chan error, 1)
	go func() { _, _, err := srv.store.JoinRoom(sess); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("join: %v", err)
		}
	case <-time.After(5 * time.Second):
		buf := make([]byte, 1<<16)
		n := runtime.Stack(buf, true)
		t.Logf("goroutines at the deadlock:\n%s", buf[:n])
		t.Fatal("JoinRoom deadlocked: the bot launch took the session lock it was already holding")
	}
	srv.store.StopBots()
}

// A seat handed to a new device must not keep the previous owner's account: the host's take is a
// transfer, and a win at that table would otherwise be credited to the player who lost the chair. The
// mid-game join path cleared it; the take path did not.
func TestTakeSeatClearsThePreviousAccount(t *testing.T) {
	srv := newTestServer(t)
	sess, _, hostToken, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.store.JoinRoom(sess); err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	for i := range sess.Room.Seats {
		sess.Room.Seats[i].Ready = true
	}
	seq := sess.Seq
	sess.mu.Unlock()
	if err := srv.store.Start(sess, 0, seq); err != nil {
		t.Fatal(err)
	}
	// Seat 1's player leaves; the host hands the chair to a new device. The account is written directly:
	// SetSeatAccount now refuses a mid-game bind (C12), and routing this setup through it would have made the
	// "the account was cleared" assertion below vacuous -- nothing would have been set to clear.
	sess.mu.Lock()
	sess.Room.Seats[1].AccountSub = "ghost"
	sess.Room.Seats[1].Left = true
	sess.Room.Seats[1].Bot = true
	sess.Room.Seats[1].Kicked = true
	sess.mu.Unlock()
	_ = hostToken
	if _, err := srv.store.TakeSeat(sess, 0, 1); err != nil {
		t.Fatalf("take seat: %v", err)
	}
	sess.mu.Lock()
	sub, left, bot, kicked := sess.Room.Seats[1].AccountSub, sess.Room.Seats[1].Left, sess.Room.Seats[1].Bot, sess.Room.Seats[1].Kicked
	sess.mu.Unlock()
	if left || bot || kicked {
		t.Fatalf("the taken seat is still marked left=%v bot=%v kicked=%v", left, bot, kicked)
	}
	if sub != "" {
		t.Fatalf("the taken seat kept account %q: a win would be credited to the player who left", sub)
	}
}

// A failed account write must not leave the run counted in memory: the caller has already marked the
// session Counted, so the game would be lost with only a log line to show for it. The account is restored
// when the save fails.
func TestFailedAccountWriteRollsBack(t *testing.T) {
	dir := t.TempDir()
	a, err := NewAuth(AuthConfig{Fake: true, Insecure: true}, dir, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Upsert("sub-1", "Kevin", ""); err != nil {
		t.Fatal(err)
	}
	// Make the write fail: replace the file with a directory of the same name.
	path := filepath.Join(dir, "accounts.json")
	_ = os.Remove(path)
	if err := os.MkdirAll(filepath.Join(path, "blocker"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordStats("sub-1", "solo", true, 0, 990001); err == nil {
		t.Fatal("a write into a directory named accounts.json reported success")
	}
	stats, ok := a.Stats("sub-1")
	if !ok {
		t.Fatal("the account vanished")
	}
	if stats.Solo.Games != 0 {
		t.Fatalf("a failed write left the run counted: %+v", stats.Solo)
	}
	a.mu.Lock()
	counted := len(a.accounts["sub-1"].CountedRuns)
	a.mu.Unlock()
	if counted != 0 {
		t.Fatalf("a failed write remembered %d run ids, so a retry would be dropped", counted)
	}
}

// A deleted session must not be re-armed by the seat book either. Delete clears the solo flag but leaves
// the room's Bot seats, so a seat write or hub tick could reconcile a fresh loop on a session that is gone
// from the store -- one StopBots can never find, and whose writer recreates the files Delete removed.
func TestDeletedRoomCannotBeReconciled(t *testing.T) {
	srv := newTestServer(t)
	sess, _, _, err := srv.store.CreateRoom("simple", engine.DefaultRules(), false, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.store.JoinRoom(sess); err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	for i := range sess.Room.Seats {
		sess.Room.Seats[i].Ready = true
	}
	sess.Room.Seats[1].Bot = true
	seq := sess.Seq
	sess.mu.Unlock()
	if err := srv.store.Start(sess, 0, seq); err != nil {
		t.Fatal(err)
	}
	srv.store.Delete(sess.ID)

	sess.mu.Lock()
	start, _, _ := reconcileBotsLocked(sess)
	running := sess.botRunning
	sess.mu.Unlock()
	if start || running {
		t.Fatal("a deleted room was reconciled into arming a bot loop")
	}
}

// A7: the arm is gated on the epoch; the apply must be too. A bot step that starts AFTER a hand-over
// projects the new game and therefore carries the new sequence, so expectedSeq accepts it -- the
// pre-mutation epoch is the only thing that can still refuse the write. Without that gate the bot plays
// one action on the game the player took back.
func TestBotStepAfterAHandOverIsRefused(t *testing.T) {
	srv, ts := newFakeAuth(t)
	resp, err := http.Post(ts.URL+"/api/sessions", "application/json",
		strings.NewReader(`{"theme":"official","tutorial":"first-lesson"}`))
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	sess, ok := srv.store.Get(created.SessionID)
	if !ok {
		t.Fatal("lesson session missing")
	}

	epoch := srv.store.BotEpoch(sess)
	start, stop, _ := srv.store.StartSoloBot(sess, epoch)
	if !start || stop == nil {
		t.Fatal("could not arm the lesson bot")
	}
	defer srv.store.StopSoloBot(sess)

	// The mutation a step must not survive: the player takes the game back.
	srv.store.HandOverLesson(sess)

	// Now the shape that expectedSeq alone accepts: fresh projection, post-mutation sequence.
	sess.mu.Lock()
	seq := sess.Seq
	actor := sess.Game.ActiveSeat
	legal := engine.LegalActions(&sess.Game)
	sess.mu.Unlock()
	if len(legal) == 0 {
		t.Fatal("no legal action to try")
	}
	act := legal[0]

	if _, _, _, err := srv.store.applyForBot(sess, actor, seq, stop, act); !errors.Is(err, ErrStaleSeq) {
		t.Fatalf("a bot step from before the hand-over applied on the taken-back game: %v", err)
	}
	// Control: a session whose arm is still current accepts the same write, so the refusal above is the
	// identity gate and not a coincidence of the sequence.
	fresh, err := srv.store.Create("", "official", engine.DefaultRules())
	if err != nil {
		t.Fatal(err)
	}
	serr := func() error {
		fresh.mu.Lock()
		defer fresh.mu.Unlock()
		fresh.botStop = make(chan struct{})
		fresh.botRunning = true
		fresh.botArmEpoch = fresh.botEpoch
		return nil
	}()
	if serr != nil {
		t.Fatal(serr)
	}
	fresh.mu.Lock()
	fstop := fresh.botStop
	fseq := fresh.Seq
	factor := fresh.Game.ActiveSeat
	flegal := engine.LegalActions(&fresh.Game)
	fresh.mu.Unlock()
	if len(flegal) == 0 {
		t.Fatal("no legal action on the control session")
	}
	if _, _, _, err := srv.store.applyForBot(fresh, factor, fseq, fstop, flegal[0]); err != nil {
		t.Fatalf("the same step with a current arm was refused: %v", err)
	}
}

// F8 wiring: a lesson session's recorded replay must carry the authored board. The engine and replay packages
// each prove their half; this proves the store actually writes it, which is the part F8 was about.
func TestLessonReplayCarriesTheOpening(t *testing.T) {
	srv, ts := newFakeAuth(t)
	resp, err := http.Post(ts.URL+"/api/sessions", "application/json",
		strings.NewReader(`{"theme":"official","tutorial":"first-lesson"}`))
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()

	srv.store.FlushWrites()
	raw, ok := srv.store.replayFile(created.SessionID)
	if !ok || len(raw) == 0 {
		t.Fatal("a lesson session wrote no replay")
	}
	line, _, _ := bytes.Cut(raw, []byte("\n"))
	// The file is a stream of envelopes, so the header is nested under "header".
	var env struct {
		Header *replay.Header `json:"header"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		t.Fatalf("header: %v", err)
	}
	h := env.Header
	if h == nil {
		t.Fatalf("first line is not a header: %s", line)
	}
	if h.Opening == nil {
		t.Fatal("the lesson replay has no opening: rebuilding it would deal the seeded board")
	}
	lesson, err := srv.tutorials.Get("first-lesson")
	if err != nil {
		t.Fatalf("first-lesson missing from the registry: %v", err)
	}
	if h.Opening.Enemy != lesson.Opening.Enemy {
		t.Fatalf("replay opening enemy = %s, the lesson authors %s", h.Opening.Enemy, lesson.Opening.Enemy)
	}
}

// C7: a failed account write must not drop the run. The old shape latched Counted under the session lock
// before the write, kept a log line on failure, and nothing ever retried -- a full disk silently erased a
// finished game. Now the run stays queued and a later flush records it.
func TestFailedStatsWriteIsRetried(t *testing.T) {
	srv := newTestServer(t)
	dir := t.TempDir()
	auth, err := NewAuth(AuthConfig{Fake: true, Insecure: true}, dir, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("auth: %v", err)
	}
	if _, err := auth.Upsert("acct-7", "Seven", ""); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	srv.store.auth = auth

	sess := wonSession(t, srv, 0)
	sess.AccountSub = "acct-7"
	records := srv.store.recordFinishedRun(sess, sess.Game)
	if len(records) != 1 {
		t.Fatalf("finished run produced %d records, want 1", len(records))
	}
	if sess.Counted {
		t.Fatal("the run was marked counted before its records were written")
	}

	// Make the write fail the way a full disk does.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	srv.store.recordStats(sess, records)
	if sess.Counted {
		t.Fatal("a failed write still marked the run counted: the game is lost permanently")
	}
	srv.store.statsMu.Lock()
	queued := len(srv.store.pendingStats)
	srv.store.statsMu.Unlock()
	if queued != 1 {
		t.Fatalf("a failed write queued %d runs, want 1", queued)
	}

	// The disk recovers: the next flush must record the run and latch it.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("chmod back: %v", err)
	}
	srv.store.flushPendingStats()
	row7, ok := auth.Stats("acct-7")
	if !ok {
		t.Fatal("the account vanished")
	}
	if row := row7; row.Solo.Games != 1 || row.Solo.Wins != 1 {
		t.Fatalf("after the retry the account row is %+v, want one solo win", row.Solo)
	}
	if !sess.Counted {
		t.Fatal("the retry recorded the run but did not latch it")
	}
	srv.store.statsMu.Lock()
	left := len(srv.store.pendingStats)
	srv.store.statsMu.Unlock()
	if left != 0 {
		t.Fatalf("%d runs still queued after a successful flush", left)
	}
}

// C10: Upsert and Rename roll back like RecordStats, so a failed save cannot leave an account the disk
// does not have (a session bound to it would answer "no such account" after a restart). The check is exact
// equality with the pre-call snapshot: any field the failed call changed is a rollback that did not happen.
func TestAccountMutationRollsBackOnAFailedSave(t *testing.T) {
	dir := t.TempDir()
	auth, err := NewAuth(AuthConfig{Fake: true, Insecure: true}, dir, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("auth: %v", err)
	}
	if _, err := auth.Upsert("acct-9", "Nine", "avatar-a"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	before, ok := auth.Get("acct-9")
	if !ok {
		t.Fatal("the seeded account is missing")
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	// Restore before TempDir's own cleanup runs, or RemoveAll fails on the unreadable directory.
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	if _, err := auth.Upsert("acct-9", "Nine", "avatar-b"); err == nil {
		t.Fatal("Upsert reported success while the save failed")
	}
	if after, _ := auth.Get("acct-9"); !reflect.DeepEqual(before, after) {
		t.Fatalf("the failed Upsert changed memory: %+v, want %+v", after, before)
	}
	if _, err := auth.Rename("acct-9", "Different"); err == nil {
		t.Fatal("Rename reported success while the save failed")
	}
	if after, _ := auth.Get("acct-9"); !reflect.DeepEqual(before, after) {
		t.Fatalf("the failed rename changed memory: %+v, want %+v", after, before)
	}
}

// C15: if the leaderboard write fails, the claim is released so the player can try again. The old shape
// left Claimed set and returned the error, so ErrAlreadyClaimed refused every retry.
func TestFailedBoardWriteReleasesTheClaim(t *testing.T) {
	srv := newTestServer(t)
	sess := wonSession(t, srv, 0)

	dir := filepath.Join(srv.store.dir, "leaderboard.json")
	if err := os.Chmod(filepath.Dir(dir), 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	if _, _, err := srv.store.Submit(sess, "Player"); err == nil {
		t.Fatal("Submit reported success while the board write failed")
	}
	sess.mu.Lock()
	claimed := sess.Claimed
	sess.mu.Unlock()
	if claimed {
		t.Fatal("a failed board write kept the claim: every retry would be refused as already claimed")
	}
	if err := os.Chmod(filepath.Dir(dir), 0o755); err != nil {
		t.Fatalf("chmod back: %v", err)
	}
	if _, _, err := srv.store.Submit(sess, "Player"); err != nil {
		t.Fatalf("the retry was refused: %v", err)
	}
}

// F11: a lesson's seat count is honoured by the deal. Boot validation replays with l.Seats (1-4), but the
// deal hard-coded NumPlayers: 1, so a co-op lesson passed Load and then refused the player at step 1.
func TestLessonDealHonoursSeatCount(t *testing.T) {
	srv := newTestServer(t)
	opening := engine.Opening{
		Enemy: "JH", Castle: []engine.CardID{"QS"}, Hand: []engine.CardID{"2H"},
		Tavern: []engine.CardID{"3C"}, JestersLeft: 1,
	}
	sess, err := srv.store.CreateWithOpening("S", "official", engine.DefaultRules(), JokerPick{}, &opening, 2)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if got := len(sess.Game.Players); got != 2 {
		t.Fatalf("a two-seat lesson dealt %d players: boot replay said 2", got)
	}
}

// The recheck's P1: a failed board write must not leave the entry behind, or the retry records it twice.
func TestFailedBoardWriteDoesNotLeaveTheEntry(t *testing.T) {
	srv := newTestServer(t)
	sess := wonSession(t, srv, 0)
	dir := filepath.Join(srv.store.dir, "leaderboard.json")
	if err := os.Chmod(filepath.Dir(dir), 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(dir), 0o755) })
	if _, _, err := srv.store.Submit(sess, "Player"); err == nil {
		t.Fatal("Submit reported success while the board write failed")
	}
	srv.store.boardMu.Lock()
	left := len(srv.store.board.Entries)
	srv.store.boardMu.Unlock()
	if left != 0 {
		t.Fatalf("a failed board write left %d entries in memory: the retry would count the run twice", left)
	}
	if err := os.Chmod(filepath.Dir(dir), 0o755); err != nil {
		t.Fatalf("chmod back: %v", err)
	}
	if _, _, err := srv.store.Submit(sess, "Player"); err != nil {
		t.Fatalf("the retry was refused: %v", err)
	}
	srv.store.boardMu.Lock()
	final := len(srv.store.board.Entries)
	srv.store.boardMu.Unlock()
	if final != 1 {
		t.Fatalf("the hall holds %d entries after one failed write and one retry, want 1", final)
	}
}

// The retired-channel half of the bot gate: a step that somehow escaped with an old stop channel is refused
// even when the epoch still matches.
func TestBotStepWithARetiredChannelIsRefused(t *testing.T) {
	srv := newTestServer(t)
	sess, err := srv.store.Create("", "official", engine.DefaultRules())
	if err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	sess.botStop = make(chan struct{})
	sess.botRunning = true
	sess.botArmEpoch = sess.botEpoch
	seq := sess.Seq
	actor := sess.Game.ActiveSeat
	legal := engine.LegalActions(&sess.Game)
	sess.mu.Unlock()
	if len(legal) == 0 {
		t.Fatal("no legal action to try")
	}
	if _, _, _, err := srv.store.applyForBot(sess, actor, seq, make(chan struct{}), legal[0]); !errors.Is(err, ErrStaleSeq) {
		t.Fatalf("a step from a retired loop applied: %v", err)
	}
}

// The end-to-end half of F8: take the file a lesson session actually wrote and run the real Verify on it. The
// two halves (Build applies the opening; the header carries it) each had a test; nothing proved they meet.
func TestLessonReplayVerifiesEndToEnd(t *testing.T) {
	srv, ts := newFakeAuth(t)
	resp, err := http.Post(ts.URL+"/api/sessions", "application/json",
		strings.NewReader(`{"theme":"official","tutorial":"first-lesson"}`))
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	srv.store.FlushWrites()

	raw, ok := srv.store.replayFile(created.SessionID)
	if !ok {
		t.Fatal("the lesson session wrote no replay")
	}
	rep, err := replay.Read(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("the recorded replay does not parse: %v", err)
	}
	game, err := rep.Verify()
	if err != nil {
		t.Fatalf("the lesson's own replay does not verify: %v", err)
	}
	lesson, err := srv.tutorials.Get("first-lesson")
	if err != nil {
		t.Fatalf("lesson: %v", err)
	}
	if game.Enemy.ID != lesson.Opening.Enemy {
		t.Fatalf("Verify rebuilt enemy %s, the lesson plays %s", game.Enemy.ID, lesson.Opening.Enemy)
	}
}

// hy4's P2: the retry-once guard was proved only on an empty board. With the board at its cap, trimBoard
// rewrites the slice during the failed write, so the rollback has to be exact or the retry writes a board that
// lost entries it should have kept (or kept a phantom).
func TestFailedBoardWriteRollsBackALargeBoard(t *testing.T) {
	srv := newTestServer(t)
	srv.store.boardMu.Lock()
	for i := 0; i < maxBoardPerTier+5; i++ {
		srv.store.board.Entries = append(srv.store.board.Entries, Entry{
			Name: "p" + strconv.Itoa(i), Theme: "official", At: time.Now().UTC(),
		})
	}
	before := len(srv.store.board.Entries)
	srv.store.boardMu.Unlock()

	sess := wonSession(t, srv, 0)
	dir := filepath.Join(srv.store.dir, "leaderboard.json")
	if err := os.Chmod(filepath.Dir(dir), 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(dir), 0o755) })
	if _, _, err := srv.store.Submit(sess, "Player"); err == nil {
		t.Fatal("Submit reported success while the board write failed")
	}
	srv.store.boardMu.Lock()
	after := len(srv.store.board.Entries)
	srv.store.boardMu.Unlock()
	if after != before {
		t.Fatalf("a failed write left the board at %d entries, want the %d it had", after, before)
	}
}

// The claim-persist branch of C15: the board write succeeded, so the win is recorded and the client must be
// told success; only the session's Claimed flag failed to reach disk, and that is a logged note, not a failure
// the player has to retry. The sessions directory is made read-only while the data directory stays writable.
//
// The claim snapshot is a QUEUED write (D-99), so the note now comes from the writer: the test drains the queue
// before reading it, exactly as shutdown does.
func TestClaimPersistFailureStillRecordsTheWin(t *testing.T) {
	srv := newTestServer(t)
	sess := wonSession(t, srv, 0)
	sessions := filepath.Join(srv.store.dir, "sessions")
	if err := os.Chmod(sessions, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(sessions, 0o755) })

	// The note is the branch's only observable; without it the test would pass even if the persist never ran.
	notes := make(chan string, 4)
	srv.store.logf = func(format string, args ...any) {
		select {
		case notes <- fmt.Sprintf(format, args...):
		default:
		}
	}
	if _, _, err := srv.store.Submit(sess, "Player"); err != nil {
		t.Fatalf("a failed claim persist failed the submit: %v", err)
	}
	// The claim is on the queue, not on the disk yet: drain it so the writer's note is there
	// to read (the submit itself must not have waited for, or failed on, this write).
	srv.store.FlushWrites()
	select {
	case note := <-notes:
		if !strings.Contains(note, "write queue") {
			t.Fatalf("the branch logged %q, want the queue's write-failure note", note)
		}
	default:
		t.Fatal("the claim persist failed silently: the branch that logs it never ran")
	}
	sess.mu.Lock()
	claimed := sess.Claimed
	sess.mu.Unlock()
	if !claimed {
		t.Fatal("the win was recorded but the claim was not kept: the same run could be submitted again")
	}
	srv.store.boardMu.Lock()
	entries := len(srv.store.board.Entries)
	srv.store.boardMu.Unlock()
	if entries != 1 {
		t.Fatalf("the hall holds %d entries after one submit, want 1", entries)
	}
}
