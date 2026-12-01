package server

// T2.3a: an idempotency replay carries the write outcome, not just the body. The
// action routes answer before their sequence gates, so a cached id whose snapshot
// never landed must not become a 200 with a board on retry. These proofs drive the
// real HTTP routes for both action paths.

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"
)

type cacheActionRoute struct {
	client   *roomClient
	sess     *Session
	path     string
	withSeat bool
	action   map[string]any
	seq      int
}

func (r cacheActionRoute) body(id string, expectedSeq int) map[string]any {
	return map[string]any{"actionId": id, "expectedSeq": expectedSeq, "action": r.action}
}

func (r cacheActionRoute) post(id string, expectedSeq int) (int, map[string]any) {
	r.client.t.Helper()
	resp, out := r.client.do(http.MethodPost, r.path, r.body(id, expectedSeq), r.withSeat)
	return resp.StatusCode, out
}

// bumpSeq stands in for a second tab moving the table on: the board still offers
// the same action, but an expectation captured before the bump is now stale.
func (r *cacheActionRoute) bumpSeq(t *testing.T) {
	t.Helper()
	r.sess.mu.Lock()
	r.sess.Seq++
	r.client.store.enqueuePersistLocked(r.sess)
	r.sess.mu.Unlock()
	if !r.client.store.drainWrites(r.sess) {
		t.Fatal("the sequence bump did not drain")
	}
	r.seq++
}

var cacheActionRoutes = []struct {
	name  string
	setup func(*testing.T) cacheActionRoute
	// lostCode is the code a retry of an id whose own save definitively failed must
	// answer (Group 0 #7). The room path distinguishes a lost save from an in-flight
	// one, so it says log_lost; the solo path still answers the single retryable
	// log_busy, which also invites a retry — just without ever re-applying the move.
	lostCode string
}{
	{"room", roomCacheActionRoute, "log_lost"},
	{"solo", soloCacheActionRoute, "log_busy"},
}

func roomCacheActionRoute(t *testing.T) cacheActionRoute {
	t.Helper()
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
	view := host.get("/api/rooms/" + host.code)
	actor := host
	legal, _ := view["state"].(map[string]any)["legal"].([]any)
	if len(legal) == 0 {
		actor = &guest
		view = guest.get("/api/rooms/" + guest.code)
		legal, _ = view["state"].(map[string]any)["legal"].([]any)
	}
	if len(legal) == 0 {
		t.Fatal("neither seat has a legal action")
	}
	return cacheActionRoute{
		client:   actor,
		sess:     sess,
		path:     "/api/rooms/" + host.code + "/actions",
		withSeat: true,
		action:   wireActionFromView(legal[0].(map[string]any)),
		seq:      int(view["seq"].(float64)),
	}
}

func soloCacheActionRoute(t *testing.T) cacheActionRoute {
	t.Helper()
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
		t.Fatal("the solo create writes did not drain")
	}
	view := c.get("/api/sessions/" + id)
	legal, _ := view["state"].(map[string]any)["legal"].([]any)
	if len(legal) == 0 {
		t.Fatal("the solo board offers no legal action")
	}
	return cacheActionRoute{
		client:   c,
		sess:     sess,
		path:     "/api/sessions/" + id + "/actions",
		withSeat: false,
		action:   wireActionFromView(legal[0].(map[string]any)),
		seq:      int(view["seq"].(float64)),
	}
}

// savedSeq reads the snapshot the client's durability promise refers to.
func savedSeq(t *testing.T, c *roomClient, sess *Session) int {
	t.Helper()
	raw, err := os.ReadFile(c.store.sessionPath(sess.ID))
	if err != nil {
		t.Fatalf("read saved session: %v", err)
	}
	var onDisk Session
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatalf("decode saved session: %v", err)
	}
	return onDisk.Seq
}

func assertRetryableNoBoard(t *testing.T, status int, out map[string]any, code string) {
	t.Helper()
	if status < http.StatusInternalServerError {
		t.Fatalf("an unconfirmed action answered %d with a board: %v", status, out)
	}
	if _, ok := out["state"]; ok {
		t.Fatalf("a retryable write failure still carried a board: %v", out)
	}
	if out["error"] != code {
		t.Fatalf("error = %v, want the %s code", out["error"], code)
	}
}

// TestUnconfirmedActionCacheNeverReplaysABoard is the P1 proof: the first attempt
// applies the move but cannot land its snapshot, and the retry that the 503 invites
// must not answer 200 with the cached body. A failing writer is restored before the
// retry so the only thing refusing it is the missing confirmation, not the disk.
// Group 0 #7: the first attempt's own failed save answers log_unavailable, while the
// retry of that same id is answered for what it now is — a save that can never
// confirm (tc.lostCode), still never a board.
func TestUnconfirmedActionCacheNeverReplaysABoard(t *testing.T) {
	for _, tc := range cacheActionRoutes {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.setup(t)
			r.client.store.writeFile = func(path string, _ []byte) error {
				return &os.PathError{Op: "open", Path: path, Err: os.ErrPermission}
			}
			status, out := r.post("unconfirmed-retry", r.seq)
			assertRetryableNoBoard(t, status, out, "log_unavailable")
			if got := savedSeq(t, r.client, r.sess); got != r.seq {
				t.Fatalf("a failed write still landed seq %d, want %d", got, r.seq)
			}

			r.client.store.writeFile = writeFileAtomic
			status, out = r.post("unconfirmed-retry", r.seq)
			assertRetryableNoBoard(t, status, out, tc.lostCode)
			if got := savedSeq(t, r.client, r.sess); got != r.seq {
				t.Fatalf("the retry landed an unconfirmed move: saved seq %d, want %d", got, r.seq)
			}
		})
	}
}

// TestConfirmedActionCacheReplaysBody is the happy-path control: once the first
// wait has succeeded, the very same retry answers 200 with the cached seq and
// events, even though its expectedSeq is stale. The saved seq must not move — the
// replay must not apply the move a second time.
func TestConfirmedActionCacheReplaysBody(t *testing.T) {
	for _, tc := range cacheActionRoutes {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.setup(t)
			status, first := r.post("confirmed-retry", r.seq)
			if status != http.StatusOK || first["state"] == nil {
				t.Fatalf("first action: %d %v, want 200 with a board", status, first)
			}
			landed := savedSeq(t, r.client, r.sess)
			if landed == r.seq {
				t.Fatalf("the confirmed answer did not land the move: saved seq still %d", landed)
			}

			status, again := r.post("confirmed-retry", r.seq)
			if status != http.StatusOK || again["state"] == nil {
				t.Fatalf("cached retry: %d %v, want 200 with a board", status, again)
			}
			if again["seq"] != first["seq"] {
				t.Fatalf("retry seq %v, want the cached %v", again["seq"], first["seq"])
			}
			if got := savedSeq(t, r.client, r.sess); got != landed {
				t.Fatalf("the replay wrote a second move: saved seq %d, want %d", got, landed)
			}
			if r.client.store.Sequence(r.sess) != landed {
				t.Fatalf("the replay applied a second move in memory: seq %d, want %d",
					r.client.store.Sequence(r.sess), landed)
			}
		})
	}
}

// TestStaleSeqRetryReusingAnID covers both ends of a reused id: a refusal at a
// stale sequence must not poison the id for the correct sequence, and once the id
// is confirmed a stale-sequence retry must replay that one answer rather than
// applying a second move.
func TestStaleSeqRetryReusingAnID(t *testing.T) {
	for _, tc := range cacheActionRoutes {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.setup(t)
			// A negative expectedSeq disables the gate, so move the sequence on first:
			// the stale value stays non-negative and the board still offers this action.
			r.bumpSeq(t)
			stale := r.seq - 1
			status, out := r.post("stale-reuse", stale)
			if status != http.StatusConflict {
				t.Fatalf("stale first attempt: %d %v, want 409", status, out)
			}
			if out["state"] == nil {
				t.Fatalf("a stale refusal carried no board for repair: %v", out)
			}

			status, applied := r.post("stale-reuse", r.seq)
			if status != http.StatusOK || applied["state"] == nil {
				t.Fatalf("the reused id was refused after a stale attempt: %d %v", status, applied)
			}
			landed := savedSeq(t, r.client, r.sess)
			if landed == r.seq {
				t.Fatalf("the reused id answered 200 without landing: saved seq still %d", landed)
			}

			status, replay := r.post("stale-reuse", r.seq)
			if status != http.StatusOK || replay["state"] == nil {
				t.Fatalf("a stale retry of a confirmed id: %d %v, want the cached 200", status, replay)
			}
			if replay["seq"] != applied["seq"] {
				t.Fatalf("the stale replay seq %v, want %v", replay["seq"], applied["seq"])
			}
			if got := savedSeq(t, r.client, r.sess); got != landed {
				t.Fatalf("the stale replay wrote a second move: saved seq %d, want %d", got, landed)
			}
		})
	}
}
