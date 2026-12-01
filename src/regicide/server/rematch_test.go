package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"regicide/engine"
)

// ---- harness --------------------------------------------------------------

// finishTheTable plays the room's game out with legal actions, driven server-side the
// way a seat's browser drives it. No timers and no sleeping: the loop is the whole
// table, so the end of the game is a fact of the next iteration, not of the clock.
func finishTheTable(t *testing.T, host *roomClient, sess *Session) {
	t.Helper()
	for step := 0; step < 600; step++ {
		sess.mu.Lock()
		if sess.Game.Phase == engine.Won || sess.Game.Phase == engine.Lost {
			sess.mu.Unlock()
			return
		}
		seat := sess.Game.ActiveSeat
		if sess.Game.SeatChoice != nil {
			seat = sess.Game.SeatChoice.By
		}
		legal := engine.LegalActions(&sess.Game)
		sess.mu.Unlock()
		if len(legal) == 0 {
			t.Fatalf("no legal action for seat %d at step %d", seat, step)
		}
		// Prefer a play so the table makes progress; any legal action is fine.
		act := legal[0]
		for _, a := range legal {
			if _, ok := a.(engine.Play); ok {
				act = a
				break
			}
		}
		if _, _, _, err := host.store.ApplyFor(sess, seat, "", -1, act); err != nil {
			t.Fatalf("step %d seat %d %s: %v", step, seat, engine.ActionName(act), err)
		}
	}
	t.Fatal("the game did not finish in 600 steps")
}

// handsLocked renders every seat's hand. Two deals are compared by their cards, never by
// a hash over a field that moves on its own (UpdatedAt, Seq, a run id): the cards are the
// game, and the rule under test is "a rematch is not the same game twice".
func handsLocked(sess *Session) string {
	var b strings.Builder
	for i, p := range sess.Game.Players {
		fmt.Fprintf(&b, "%d:", i)
		for _, c := range p.Hand {
			fmt.Fprintf(&b, "%s.%d.%d,", c.ID, c.Rank, c.Suit)
		}
		b.WriteString("|")
	}
	return b.String()
}

// raw performs one request and returns the body as bytes: the replay download is ndjson,
// so the JSON helper would decode it into nothing.
func (c *roomClient) raw(method, path string) []byte {
	c.t.Helper()
	req, err := http.NewRequest(method, c.srv.URL+path, nil)
	if err != nil {
		c.t.Fatalf("request: %v", err)
	}
	req.Header.Set("X-Regicide-Seat", fmt.Sprintf("%d:%s", c.seat, c.token))
	resp, err := c.srv.Client().Do(req)
	if err != nil {
		c.t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatalf("read: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		c.t.Fatalf("GET %s: %d %s", path, resp.StatusCode, body)
	}
	return body
}

// seqOf reads the room's sequence without a request, so a test can post a write with the
// sequence it means instead of one a GET has just refreshed.
func seqOf(t *testing.T, sess *Session) int {
	t.Helper()
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.Seq
}

// rematchFacts reads the flags the room view publishes, under the lock.
func rematchFacts(t *testing.T, sess *Session) (lobby, rematch bool, phase engine.Phase) {
	t.Helper()
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.Room.Lobby, sess.Room.Rematch, sess.Game.Phase
}

func roomOf(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	room, ok := body["room"].(map[string]any)
	if !ok {
		t.Fatalf("no room view: %v", body)
	}
	return room
}

func num(t *testing.T, v any) int {
	t.Helper()
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("%v is not a number", v)
	}
	return int(f)
}

// ---- D-102: Play again returns the room to a rematch lobby -----------------

// TestRematchKeepsEverySeatInALobby is the inverted repro of the operator's report: two
// humans and two bots lose, the host presses Play again, and the other human must still be
// sitting at the table — with their own credential, in their own chair, in a room the view
// names as waiting for a rematch rather than as a fresh deal.
//
// This was TestPlayAgainKeepsEveryHumanSeat, which asserted the opposite shape: that the
// room had already been re-dealt (no lobby, a new board). The bug it pinned is real and
// stays pinned here; what changed is that the server now returns to a waiting room and the
// next deal is Start's (D-102 item 1).
func TestRematchKeepsEverySeatInALobby(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	guest := *host
	guest.join()
	// Two bots, as reported.
	for i := 0; i < 2; i++ {
		if resp, out := host.addBot(); resp.StatusCode != http.StatusOK {
			t.Fatalf("addbot: %d %v", resp.StatusCode, out)
		}
	}
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	guestName := seatRows(t, host.get("/api/rooms/"+host.code))[1]["name"].(string)
	finishTheTable(t, host, sess)

	before := seqOf(t, sess)
	// The crown is the only authority for /again: the guest has a valid credential,
	// but its own request must be refused before the host changes the state (P2-1).
	nonHostResp, nonHostOut := guest.again()
	if nonHostResp.StatusCode != http.StatusConflict || nonHostOut["error"] != "not_host" {
		t.Fatalf("a non-host re-dealt the table: %d error=%v, want 409 not_host", nonHostResp.StatusCode, nonHostOut["error"])
	}

	resp, out := host.again()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}

	// The room says what it is: waiting for the next deal, not a lobby and not a fresh game.
	lobby, rematch, phase := rematchFacts(t, sess)
	if !rematch {
		t.Fatal("Play again did not put the room into the rematch state")
	}
	if lobby {
		t.Fatal("the rematch state was written into Room.Lobby")
	}
	if phase != engine.Won && phase != engine.Lost {
		t.Fatalf("the finished game was thrown away: phase = %v", phase)
	}
	answer := roomOf(t, out)
	if answer["rematch"] != true {
		t.Fatalf("the /again answer does not report the rematch state: %v", answer)
	}
	if answer["lobby"] != false {
		t.Fatalf("the /again answer calls a rematch lobby a lobby: %v", answer)
	}
	if num(t, out["seq"]) <= before {
		t.Fatalf("the state change did not advance the sequence: %v -> %v", before, out["seq"])
	}

	// The guest's own credential must still open the table, the chair must still be the
	// guest's, and the board on screen must still be the game they played.
	body := guest.get("/api/rooms/" + host.code)
	room := roomOf(t, body)
	if room["rematch"] != true || room["lobby"] != false {
		t.Fatalf("the guest does not see a rematch lobby: %v", room)
	}
	seats := seatRows(t, body)
	if len(seats) != 4 {
		t.Fatalf("seats = %d, want 4", len(seats))
	}
	row := seats[1]
	if row["you"] != true {
		t.Errorf("seat 1 is not the guest's any more: %v", row)
	}
	if row["name"] != guestName {
		t.Errorf("seat 1 name = %v, want %s", row["name"], guestName)
	}
	if bot, _ := row["bot"].(bool); bot {
		t.Errorf("seat 1 became a bot after Play again: %v", row)
	}
	if left, _ := row["left"].(bool); left {
		t.Errorf("seat 1 is marked left after Play again: %v", row)
	}
	if kicked, _ := row["kicked"].(bool); kicked {
		t.Errorf("seat 1 is marked kicked after Play again: %v", row)
	}
	// Every bot keeps its chair: a rematch is the same table, not a new one.
	for _, i := range []int{2, 3} {
		if bot, _ := seats[i]["bot"].(bool); !bot {
			t.Errorf("seat %d stopped being a bot: %v", i, seats[i])
		}
	}
	state, ok := body["state"].(map[string]any)
	if !ok {
		t.Fatalf("the finished game is not readable in the rematch lobby: %v", body)
	}
	if got := num(t, state["viewerSeat"]); got != 1 {
		t.Errorf("guest viewerSeat = %d, want 1", got)
	}
	if got := state["phase"]; got != "won" && got != "lost" {
		t.Errorf("state phase = %v, want the finished game", got)
	}
	if room["startable"] != true {
		t.Errorf("the rematch lobby cannot be dealt from: %v", room)
	}
}

// TestRematchBotFillCannotDisplaceAPresentHuman: a rematch keeps its finished game and
// its seat book, so bot fill must not turn a dropped stream into a free chair. The owner's
// credential is still valid (T1.2); a newcomer with the room code must not overwrite it
// while the owner is still the seat's player (P1-1).
func TestRematchBotFillCannotDisplaceAPresentHuman(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	// Pin the first term of sweepBotFill's guard. With BotFill off, !BotFill would
	// short-circuit and the no-sweep assertion would pass with or without the
	// rematch term: it would measure the option, not the rematch state.
	setBotFill(t, host, true)
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	finishTheTable(t, host, sess)
	if resp, out := host.again(); resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}

	// The guest's stream dropped: past the bot-fill grace, but with its token intact.
	idleSeat(t, host, 1, botFillAfter+time.Second)
	if host.store.sweepBotFill(sess) {
		t.Error("sweep filled a rematch chair: the silent guest's seat was given to a bot")
	}
	sess.mu.Lock()
	bot, left, hash := sess.Room.Seats[1].Bot, sess.Room.Seats[1].Left, sess.Room.Seats[1].TokenHash
	sess.mu.Unlock()
	if bot || left {
		t.Errorf("the guest's rematch chair was taken: bot=%v left=%v", bot, left)
	}
	if hash == "" {
		t.Error("the guest's seat lost its credential in the rematch")
	}
	if seat, ok := sess.SeatFor(guest.token); !ok || seat != 1 {
		t.Errorf("the guest's token no longer owns seat 1: seat %d ok=%v", seat, ok)
	}

	// Every chair is still owned, so the room code cannot buy one.
	newcomer := &roomClient{t: t, srv: host.srv, store: host.store, code: host.code}
	resp, out := newcomer.do(http.MethodPost, "/api/rooms/"+host.code+"/join", nil, false)
	if resp.StatusCode != http.StatusConflict || out["error"] != "game_started" {
		t.Errorf("a newcomer joined a full rematch table: %d error=%v seat=%v, want 409 game_started", resp.StatusCode, out["error"], out["seat"])
	}
	if seat, ok := sess.SeatFor(guest.token); !ok || seat != 1 {
		t.Errorf("the guest's token was displaced from its own chair: seat %d ok=%v", seat, ok)
	}

	// Even a chair already marked Bot (an old fill, or a host toggle) is the owner's:
	// the stream heartbeat reclaims it the way TouchSeat does, and bumps once.
	sess.mu.Lock()
	sess.Room.Seats[1].Bot = true
	sess.mu.Unlock()
	before := seqOf(t, sess)
	_, reclaimed := host.store.touchSubscribers(sess, []subFrame{{seat: 1}})
	if !reclaimed {
		t.Fatal("the stream heartbeat did not reclaim the guest's bot-filled seat")
	}
	sess.mu.Lock()
	bot, left = sess.Room.Seats[1].Bot, sess.Room.Seats[1].Left
	sess.mu.Unlock()
	if bot || left {
		t.Fatalf("the heartbeat left the guest's seat as a bot: bot=%v left=%v", bot, left)
	}
	if got := seqOf(t, sess); got != before+1 {
		t.Fatalf("the reclaim bumped the sequence %d -> %d, want exactly one step", before, got)
	}
	if seat, ok := sess.SeatFor(guest.token); !ok || seat != 1 {
		t.Fatalf("the reclaim displaced the guest's token: seat %d ok=%v", seat, ok)
	}
	resp, out = newcomer.do(http.MethodPost, "/api/rooms/"+host.code+"/join", nil, false)
	if resp.StatusCode != http.StatusConflict || out["error"] != "game_started" {
		t.Fatalf("a newcomer took the reclaimed seat: %d error=%v seat=%v, want 409 game_started", resp.StatusCode, out["error"], out["seat"])
	}
}

// TestHeartbeatNeverReclaimsATokenlessChair: the heartbeat snapshots its subscribers
// before taking sess.mu, so a leave or kick can clear a chair's token in the gap. The
// tick must not then clear Bot/Left on that chair: it would hide a genuinely free seat
// from a join while the crown could still be elected onto it (round-2 P2-1).
func TestHeartbeatNeverReclaimsATokenlessChair(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	// Pin the option this test reasons about, as its sibling does: with the host-facing
	// default off, a chair that is Bot/Left for some other reason would pass the
	// no-reclaim assertion while measuring the option instead of the heartbeat.
	setBotFill(t, host, true)
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	finishTheTable(t, host, sess)
	if resp, out := host.again(); resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}

	// The guest leaves after the heartbeat's snapshot but before it takes sess.mu:
	// removeSeatLocked clears the token and leaves the chair marked Bot/Left.
	if resp, out := guest.do(http.MethodPost, "/api/rooms/"+host.code+"/leave", nil, true); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("leave: %d %v", resp.StatusCode, out)
	}
	sess.mu.Lock()
	rs := sess.Room.Seats[1]
	sess.mu.Unlock()
	if rs.TokenHash != "" || !rs.Bot || !rs.Left {
		t.Fatalf("the leave did not free the chair: bot=%v left=%v hash=%q", rs.Bot, rs.Left, rs.TokenHash)
	}

	// The stale snapshot still names seat 1, whose owner was present when it was taken.
	before := seqOf(t, sess)
	_, reclaimed := host.store.touchSubscribers(sess, []subFrame{{seat: 1}})
	if reclaimed {
		t.Fatal("the heartbeat reclaimed a chair whose token was already gone")
	}
	sess.mu.Lock()
	bot, left, hash := sess.Room.Seats[1].Bot, sess.Room.Seats[1].Left, sess.Room.Seats[1].TokenHash
	sess.mu.Unlock()
	if !bot || !left || hash != "" {
		t.Fatalf("the heartbeat cleaned a tokenless chair: bot=%v left=%v hash=%q", bot, left, hash)
	}
	if got := seqOf(t, sess); got != before {
		t.Fatalf("the tokenless reclaim bumped the sequence %d -> %d", before, got)
	}

	// The chair is still joinable, which is the state the old reclaim destroyed.
	newcomer := &roomClient{t: t, srv: host.srv, store: host.store, code: host.code}
	joined := newcomer.join()
	if got := num(t, joined["seat"]); got != 1 {
		t.Fatalf("the newcomer took seat %v, want the freed chair 1: %v", got, joined)
	}
}

// TestRematchDealsAFreshGameInANamedSeedRoom is D-102 item 2: a named seed is a fixture for
// tests and lessons, and re-dealing the identical game is not a rematch. The comparison is
// on the cards the seats were dealt.
func TestRematchDealsAFreshGameInANamedSeedRoom(t *testing.T) {
	host := newRoomClient(t)
	resp, out := host.do(http.MethodPost, "/api/rooms", map[string]any{
		"theme": "simple", "seed": "AAAA",
	}, false)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create a named-seed room: %d %v", resp.StatusCode, out)
	}
	host.code = out["code"].(string)
	host.seat = int(out["seat"].(float64))
	host.token = out["token"].(string)
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)

	sess.mu.Lock()
	firstSeed := sess.Game.Seed
	first := handsLocked(sess)
	sess.mu.Unlock()
	if firstSeed != "AAAA" {
		t.Fatalf("the named seed was not used: %q", firstSeed)
	}
	if first == "" {
		t.Fatal("no cards were dealt")
	}

	endGameForTest(t, sess)
	if resp, out := host.again(); resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}
	sess.mu.Lock()
	if got := sess.Pending.Seed; got != "" {
		sess.mu.Unlock()
		t.Fatalf("the rematch kept the named seed %q: Start would re-deal the same game", got)
	}
	if got := handsLocked(sess); got != first {
		sess.mu.Unlock()
		t.Fatal("Play again dealt a game: it must only change the state")
	}
	sess.mu.Unlock()

	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start the rematch: %d %v", resp.StatusCode, out)
	}
	sess.mu.Lock()
	secondSeed := sess.Game.Seed
	second := handsLocked(sess)
	sess.mu.Unlock()
	if second == first {
		t.Fatalf("the rematch dealt the identical game (seed %q, hands %s)", secondSeed, first)
	}
	if secondSeed == "AAAA" {
		t.Fatalf("the rematch reused the named seed %q", secondSeed)
	}
}

// TestRematchKeepsTheFinishedLogUntilStart is D-102 item 3: the log rotates in Start, so
// while the table waits in the rematch lobby the finished game's result and downloadable
// replay are still there — the thing a rotation on /again would have taken away.
func TestRematchKeepsTheFinishedLogUntilStart(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	finishTheTable(t, host, sess)
	host.store.FlushWrites()

	finishedLog := mustRead(t, host.store.replayPath(sess.ID))
	if len(finishedLog) == 0 {
		t.Fatal("the finished game wrote no log")
	}
	numbered := filepath.Join(host.store.dir, "replays", sess.ID+".game1.jsonl")

	if resp, out := host.again(); resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}
	host.store.FlushWrites()

	// Nothing rotated yet: the download from the rematch lobby is the game that was played.
	if _, err := os.Stat(numbered); !os.IsNotExist(err) {
		t.Fatalf("Play again rotated the log (%v): the result would be unreachable", err)
	}
	if got := mustRead(t, host.store.replayPath(sess.ID)); string(got) != string(finishedLog) {
		t.Fatal("the log in place in the rematch lobby is not the finished game's")
	}
	body := host.get("/api/rooms/" + host.code)
	download := host.raw(http.MethodGet, "/api/rooms/"+host.code+"/replay")
	if string(download) != string(finishedLog) {
		t.Fatalf("the downloaded replay is %d bytes, want the finished game's %d", len(download), len(finishedLog))
	}
	room := roomOf(t, body)
	if room["rematch"] != true {
		t.Fatalf("the room is not waiting for a rematch: %v", room)
	}
	state := body["state"].(map[string]any)
	if got := state["phase"]; got != "won" && got != "lost" {
		t.Fatalf("the result is not served in the rematch lobby: phase = %v", got)
	}

	// The board is readable but not playable: a rematch lobby has no game to act in, so the
	// room refuses the action by its own state instead of letting the engine answer "the
	// game is over".
	actResp, actOut := host.do(http.MethodPost, "/api/rooms/"+host.code+"/actions", map[string]any{
		"actionId":    "rematch-1",
		"expectedSeq": num(t, body["seq"]),
		"action":      map[string]any{"type": "yield"},
	}, true)
	if actResp.StatusCode != http.StatusConflict || actOut["error"] != "game_started" {
		t.Fatalf("an action in the rematch lobby: %d %v, want 409 game_started", actResp.StatusCode, actOut)
	}

	// Start is the only place that deals, and it is where the rotation happens.
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start the rematch: %d %v", resp.StatusCode, out)
	}
	host.store.FlushWrites()
	if got := mustRead(t, numbered); string(got) != string(finishedLog) {
		t.Fatal("the finished game was not kept under its numbered name at the deal")
	}
	if got := mustRead(t, host.store.replayPath(sess.ID)); string(got) == string(finishedLog) {
		t.Fatal("the new game is writing into the finished game's log")
	}
	if _, rematch, _ := rematchFacts(t, sess); rematch {
		t.Fatal("the deal left the room in the rematch state")
	}
}

// TestDeleteInARematchLobbyCancels is D-102 item 4: a room waiting for a rematch holds the
// finished game and its log, so DELETE cancels it for everyone instead of destroying it —
// the rule a dealt table already had (F-25).
//
// The second half is a classification-flip CONTROL, not a proof of the `|| Rematch`
// term: with Lobby=false, `!Lobby` alone makes `started` true at every game phase, so
// flipping only Rematch cannot make DELETE destroy. Only the rejected classification
// (Rematch=false, Lobby=true) can; that control proves the classification matters, not
// that the added term is what carries it.
func TestDeleteInARematchLobbyCancels(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	finishTheTable(t, host, sess)
	if resp, out := host.again(); resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}
	host.store.FlushWrites()
	logPath := host.store.replayPath(sess.ID)

	if resp, out := host.do(http.MethodDelete, "/api/rooms/"+host.code, nil, true); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete in the rematch lobby: %d %v", resp.StatusCode, out)
	}
	if _, ok := host.store.ByCode(host.code); !ok {
		t.Fatal("DELETE destroyed a rematch lobby instead of cancelling it")
	}
	if _, ok := host.store.replayFile(sess.ID); !ok {
		t.Fatal("the finished game's log went with the cancel")
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("the log is gone: %v", err)
	}
	body := guest.get("/api/rooms/" + host.code)
	if roomOf(t, body)["cancelled"] != true {
		t.Error("the other seat did not learn the rematch lobby was cancelled")
	}
	if roomOf(t, body)["startable"] == true {
		t.Error("a cancelled rematch lobby still offers a deal")
	}
	// A cancelled waiting room is a dead end: neither route may deal or re-arm it.
	if resp, out := host.again(); resp.StatusCode != http.StatusConflict || out["error"] != "game_cancelled" {
		t.Fatalf("again on a cancelled rematch lobby: %d %v, want 409 game_cancelled", resp.StatusCode, out)
	}
	if resp, out := guest.start(); resp.StatusCode != http.StatusConflict || out["error"] != "game_cancelled" {
		t.Fatalf("start on a cancelled rematch lobby: %d %v, want 409 game_cancelled", resp.StatusCode, out)
	}

	// Classification-flip control (not a term proof): with Lobby=false, DELETE always
	// cancels. Classify the room the way D-102 forbids and DELETE destroys it.
	other := newRoomClient(t)
	other.createRoom("simple")
	otherGuest := *other
	otherGuest.join()
	if resp, out := other.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	otherSess := mustSession(t, other)
	finishTheTable(t, other, otherSess)
	if resp, out := other.again(); resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}
	otherSess.mu.Lock()
	otherSess.Room.Rematch = false
	otherSess.Room.Lobby = true
	otherSess.Game.Phase = engine.Step1Await // a live phase: the classification is the only input
	otherSess.mu.Unlock()
	if _, lobby, started := other.store.lobbyFacts(otherSess); lobby != true || started {
		t.Fatalf("classification control did not flip: lobby=%v started=%v", lobby, started)
	}
	if resp, out := other.do(http.MethodDelete, "/api/rooms/"+other.code, nil, true); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete a classified-as-lobby rematch: %d %v", resp.StatusCode, out)
	}
	if _, ok := other.store.ByCode(other.code); ok {
		t.Fatal("classification control failed: a room classified as a lobby still cancelled on DELETE")
	}
}

// TestRoomsDoesNotListARematchLobby: nobody may take a new chair in a room that has been
// dealt to, so the front page must not offer it. Revert proof: flip only the !rematch term
// (Lobby stays false and the phase is made non-terminal, so the finished rule cannot hide
// the room) and it is listed again. A classification flip would prove neither term.
func TestRoomsDoesNotListARematchLobby(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	finishTheTable(t, host, sess)
	if resp, out := host.again(); resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}

	// The finished-table rule hides a won room independently. Move the phase off the
	// terminal value so only the !rematch term can keep this waiting room off the
	// join screen, in the assertion and in the revert proof alike.
	sess.mu.Lock()
	sess.Game.Phase = engine.Step1Await
	lobby, rematch := sess.Room.Lobby, sess.Room.Rematch
	sess.mu.Unlock()
	if lobby || !rematch {
		t.Fatalf("the test setup is not a rematch of a dealt table: lobby=%v rematch=%v", lobby, rematch)
	}
	listing := func() []any {
		resp, out := host.do(http.MethodGet, "/api/rooms", nil, false)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list: %d %v", resp.StatusCode, out)
		}
		return out["rooms"].([]any)
	}
	if rooms := listing(); len(rooms) != 0 {
		t.Fatalf("the rematch lobby is on the join screen: %v", rooms)
	}

	// Revert proof: only the rematch term is cleared; Lobby and the live phase stay.
	sess.mu.Lock()
	sess.Room.Rematch = false
	sess.mu.Unlock()
	rooms := listing()
	if len(rooms) != 1 || rooms[0].(map[string]any)["code"] != host.code {
		t.Fatalf("revert proof failed: with only Rematch cleared the room is not listed either, so this test does not measure the !rematch term: %v", rooms)
	}
}

// TestRematchLeaveAndKickKeepTheDealtSeatNumbers: in a rematch lobby the chairs are the
// table's, not a waiting room's. A leave or a kick marks the chair and keeps every other
// seat's number and token; a newcomer takes a free dealt chair, never a new one. A lobby
// that cannot start is exactly what renumbering here would build.
func TestRematchLeaveAndKickKeepTheDealtSeatNumbers(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	first := *host
	first.join()
	second := *host
	second.join()
	if resp, out := host.addBot(); resp.StatusCode != http.StatusOK {
		t.Fatalf("addbot: %d %v", resp.StatusCode, out)
	}
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	finishTheTable(t, host, sess)
	if resp, out := host.again(); resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}

	// The player in seat 2 walks out of the waiting room.
	if resp, out := second.do(http.MethodPost, "/api/rooms/"+host.code+"/leave", nil, true); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("leave: %d %v", resp.StatusCode, out)
	}
	body := host.get("/api/rooms/" + host.code)
	seats := seatRows(t, body)
	if len(seats) != 4 {
		t.Fatalf("a leave in the rematch lobby removed a chair: %d seats", len(seats))
	}
	for i, row := range seats {
		if num(t, row["seat"]) != i {
			t.Fatalf("seat %d was renumbered to %v: %v", i, row["seat"], seats)
		}
	}
	if left, _ := seats[2]["left"].(bool); !left {
		t.Fatalf("seat 2 was not marked left: %v", seats[2])
	}
	// No renumbering means the other seats keep their tokens: seat 1 is still the first guest's.
	if got := seatRows(t, first.get("/api/rooms/"+host.code))[1]; got["you"] != true {
		t.Fatalf("seat 1 changed owner after a leave: %v", got)
	}

	// A newcomer joins the dealt table, in the chair the leave freed — not a new one.
	newcomer := *host
	joined := newcomer.join()
	if num(t, joined["seat"]) != 2 {
		t.Fatalf("the newcomer took seat %v, want the freed chair 2", joined["seat"])
	}
	if seats := seatRows(t, host.get("/api/rooms/"+host.code)); len(seats) != 4 {
		t.Fatalf("a join added a chair to a dealt table: %d seats", len(seats))
	}

	// The host kicks the first guest: the chair stays, marked, and its token dies.
	if resp, out := host.do(http.MethodDelete, "/api/rooms/"+host.code+"/seats/1", nil, true); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("kick: %d %v", resp.StatusCode, out)
	}
	seats = seatRows(t, host.get("/api/rooms/"+host.code))
	if len(seats) != 4 {
		t.Fatalf("a kick in the rematch lobby removed a chair: %d seats", len(seats))
	}
	for i, row := range seats {
		if num(t, row["seat"]) != i {
			t.Fatalf("seat %d was renumbered by a kick to %v", i, row["seat"])
		}
	}
	if kicked, _ := seats[1]["kicked"].(bool); !kicked {
		t.Fatalf("seat 1 was not marked kicked: %v", seats[1])
	}
	if resp, _ := first.do(http.MethodGet, "/api/rooms/"+host.code, nil, true); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the kicked seat's token still opens the room: %d", resp.StatusCode)
	}

	// And the room still deals: the same four chairs, a new game.
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start the rematch: %d %v", resp.StatusCode, out)
	}
	if _, rematch, _ := rematchFacts(t, sess); rematch {
		t.Fatal("the rematch state survived the deal")
	}
	after := host.get("/api/rooms/" + host.code)
	room := roomOf(t, after)
	if _, ok := room["rematch"]; ok {
		t.Fatalf("the room view still reports a rematch after the deal: %v", room)
	}
	if got := num(t, room["players"]); got != 4 {
		t.Fatalf("the rematch dealt %d seats, want 4", got)
	}
	if phase := after["state"].(map[string]any)["phase"]; phase == "won" || phase == "lost" {
		t.Fatalf("the rematch is still serving the finished game: phase = %v", phase)
	}
}

// TestRematchJoinBindsTheSignedInPlayerForTheNextDeal is T1.7: a join clears the
// chair's previous account because the seat changes hands, and the lobby-only bind
// refuses a rematch (its seats keep the owners they finished with). Left at that, a
// signed-in newcomer's chair belonged to nobody when the host dealt, so the run they
// played was never recorded. The rematch lobby is the one dealt state whose next deal
// has not happened, so the join that takes the chair binds its account in the same
// critical section that picked it — and a live dealt table still refuses, which
// TestJoinBindsOnlyBeforeTheDeal pins.
func TestRematchJoinBindsTheSignedInPlayerForTheNextDeal(t *testing.T) {
	host := newRoomClientWithOptions(t, Options{
		DataDir: t.TempDir(),
		Logger:  log.New(io.Discard, "", 0),
		Auth:    AuthConfig{Fake: true, Insecure: true},
	})
	host.createRoom("simple")
	guest := *host
	guest.join()
	if resp, out := host.addBot(); resp.StatusCode != http.StatusOK {
		t.Fatalf("addbot: %d %v", resp.StatusCode, out)
	}
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	finishTheTable(t, host, sess)
	if resp, out := host.again(); resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}

	// A signed-in player takes the bot's chair in the rematch lobby.
	cookies := signIn(t, host.srv)
	withCookies := func(req *http.Request) *http.Request {
		for _, c := range cookies {
			req.AddCookie(c)
		}
		return req
	}
	joinReq, err := http.NewRequest(http.MethodPost, host.srv.URL+"/api/rooms/"+host.code+"/join", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	joinResp, err := http.DefaultClient.Do(withCookies(joinReq))
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	joinOut := map[string]any{}
	_ = json.NewDecoder(joinResp.Body).Decode(&joinOut)
	joinResp.Body.Close()
	if joinResp.StatusCode != http.StatusOK {
		t.Fatalf("rematch join: %d %v", joinResp.StatusCode, joinOut)
	}
	seat := num(t, joinOut["seat"])
	sess.mu.Lock()
	sub := sess.Room.Seats[seat].AccountSub
	sess.mu.Unlock()
	if sub != "fake-subject" {
		t.Fatalf("the signed-in player's rematch chair is bound to %q, want fake-subject: the next deal's run belongs to nobody", sub)
	}

	// The host deals the rematch, the table finishes, and the run is on that account.
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start the rematch: %d %v", resp.StatusCode, out)
	}
	finishTheTable(t, host, sess)
	statsReq, err := http.NewRequest(http.MethodGet, host.srv.URL+"/api/account/stats", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	statsResp, err := http.DefaultClient.Do(withCookies(statsReq))
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	defer statsResp.Body.Close()
	var stats struct {
		Stats map[string]struct {
			Games int `json:"games"`
		} `json:"stats"`
	}
	if err := json.NewDecoder(statsResp.Body).Decode(&stats); err != nil {
		t.Fatalf("stats: %v", err)
	}
	if got := stats.Stats["threeP"].Games; got != 1 {
		t.Fatalf("the rematch run recorded %d threeP games for the signed-in joiner, want 1", got)
	}
}

// TestPlayAgainReelectsAHostThatIsGone is D-102 item 1's election. The crown only moves to a
// seat that has been seen in the last 90 s (D-60), and /again does not stamp the caller's
// presence the way a poll does: a host that has been silent past takeAfter hands the waiting
// room to the seat that is actually there, and that seat deals.
func TestPlayAgainReelectsAHostThatIsGone(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	finishTheTable(t, host, sess)
	// Five silent minutes for the crown, and the guest was here a moment ago. The post
	// below carries its own sequence, because the GET the helper would make first refreshes
	// the caller's presence and the election would never run.
	idleSeat(t, host, 0, takeAfter+time.Minute)
	before := seqOf(t, sess)

	resp, out := host.do(http.MethodPost, "/api/rooms/"+host.code+"/again", map[string]any{"expectedSeq": before}, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}
	if got := num(t, roomOf(t, out)["hostSeat"]); got != 1 {
		t.Fatalf("the rematch lobby kept a host that is not there: hostSeat = %d, want 1", got)
	}
	// The election moves the crown and bumps the sequence. Play again must not bump
	// again: live.js reads a two-step gap as a lost frame and repairs for nothing.
	if got := num(t, out["seq"]); got != before+1 {
		t.Fatalf("the /again state change jumped %d -> %d, want exactly one step", before, got)
	}
	if got := hostSeatOf(t, host); got != 1 {
		t.Fatalf("host seat = %d, want 1 (the seat still at the table)", got)
	}
	// The old host holds no menu; the new one deals.
	if resp, out := host.start(); resp.StatusCode != http.StatusConflict || out["error"] != "not_host" {
		t.Fatalf("the gone host dealt the rematch: %d %v, want 409 not_host", resp.StatusCode, out)
	}
	if resp, out := guest.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("the new host could not deal the rematch: %d %v", resp.StatusCode, out)
	}
}

// TestRematchKeepsTheCrownWithTheSeatThatStayed: the previous host leaves the finished
// table, the crown passes to the seat that is still there, and Play again must not put it
// back on the empty chair.
func TestRematchKeepsTheCrownWithTheSeatThatStayed(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	finishTheTable(t, host, sess)

	// The host walks out of the finished game.
	if resp, out := host.do(http.MethodPost, "/api/rooms/"+host.code+"/leave", nil, true); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("leave: %d %v", resp.StatusCode, out)
	}
	if got := hostSeatOf(t, host); got != 1 {
		t.Fatalf("host seat after the host left = %d, want 1", got)
	}
	resp, out := guest.again()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}
	if got := num(t, roomOf(t, out)["hostSeat"]); got != 1 {
		t.Fatalf("Play again restored the crown to the seat that left: hostSeat = %d", got)
	}
	seats := seatRows(t, out)
	if left, _ := seats[0]["left"].(bool); !left {
		t.Fatalf("the seat that left is not marked left in the rematch lobby: %v", seats[0])
	}
	if resp, out := guest.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("the remaining seat could not deal the rematch: %d %v", resp.StatusCode, out)
	}
}

// TestRematchSurvivesARestart: the rematch state is the room's state, so a restart is a
// reconnect, not the end of the table. The seats, the credentials and the finished game all
// come back, and the next deal happens from the reloaded store.
func TestRematchSurvivesARestart(t *testing.T) {
	host := newRoomClient(t)
	host.createRoom("simple")
	guest := *host
	guest.join()
	if resp, out := host.start(); resp.StatusCode != http.StatusOK {
		t.Fatalf("start: %d %v", resp.StatusCode, out)
	}
	sess := mustSession(t, host)
	finishTheTable(t, host, sess)
	host.store.FlushWrites()
	finishedLog := mustRead(t, host.store.replayPath(sess.ID))
	if resp, out := host.again(); resp.StatusCode != http.StatusOK {
		t.Fatalf("again: %d %v", resp.StatusCode, out)
	}
	// The flush was removed so the restart test no longer depends on a drain.
	// This test cannot discriminate confirmed from queued by construction, because a
	// queued write lands before the loopback reload.
	// The proof that PlayAgain is confirmed is TestStateReturningRoomWritesAreConfirmed/play_again,
	// which parks the writer and does fail under that negative control.
	dir := host.store.dir

	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	t.Cleanup(func() { reloaded.StopBots() })
	back, ok := reloaded.ByCode(host.code)
	if !ok {
		t.Fatal("the rematch lobby did not survive the restart")
	}
	back.mu.Lock()
	rematch, lobby, phase := back.Room.Rematch, back.Room.Lobby, back.Game.Phase
	players, crown := len(back.Room.Seats), back.Room.HostSeat
	back.mu.Unlock()
	if !rematch {
		t.Fatal("the reloaded room is not in the rematch state")
	}
	if lobby {
		t.Fatal("the reloaded room came back as a lobby")
	}
	if phase != engine.Won && phase != engine.Lost {
		t.Fatalf("the finished game did not survive: phase = %v", phase)
	}
	if players != 2 {
		t.Fatalf("seats after the restart = %d, want 2", players)
	}
	if seat, ok := back.SeatFor(guest.token); !ok || seat != 1 {
		t.Fatalf("the guest's credential did not survive: seat %d ok=%v", seat, ok)
	}
	if _, ok := reloaded.replayFile(back.ID); !ok {
		t.Fatal("the finished game's log did not survive")
	}

	// The reloaded table deals its rematch, as the running one would.
	if err := reloaded.Start(back, crown, seqOf(t, back)); err != nil {
		t.Fatalf("deal the rematch after a restart: %v", err)
	}
	back.mu.Lock()
	phase = back.Game.Phase
	rematch = back.Room.Rematch
	back.mu.Unlock()
	if rematch {
		t.Fatal("the deal after the restart left the room in the rematch state")
	}
	if phase == engine.Won || phase == engine.Lost {
		t.Fatalf("the deal after the restart served the finished game: phase = %v", phase)
	}
	reloaded.FlushWrites()
	if got := mustRead(t, filepath.Join(dir, "replays", back.ID+".game1.jsonl")); string(got) != string(finishedLog) {
		t.Fatal("the finished game was not kept under its numbered name")
	}
}
