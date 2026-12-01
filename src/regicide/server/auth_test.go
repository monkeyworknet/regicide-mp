package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newFakeAuth builds a server with the staging fake provider, which exercises the whole cookie and
// state path without a Google client (ADR-016). Real-provider calls are the one thing these tests
// cannot make, and they are the operator's credentials to supply.
func newFakeAuth(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	srv, err := New(Options{
		DataDir: t.TempDir(),
		Auth:    AuthConfig{Fake: true, Insecure: true},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	// Bounded teardowns: FlushWrites and StopBots take the session lock a wedged handler would hold, and
	// ts.Close waits on outstanding handlers. Unbounded, one wedged stats test hung the whole package with
	// nothing printed -- the class cleanupBounded exists for (E6). t.Cleanup runs LIFO: stop, flush, close.
	t.Cleanup(func() { cleanupBounded(t, "close server", ts.Close) })
	t.Cleanup(func() { cleanupBounded(t, "flush writes", srv.FlushWrites) })
	t.Cleanup(func() { cleanupBounded(t, "stop bots", srv.store.StopBots) })
	return srv, ts
}

// signIn walks the real flow — start, redirect, callback — and returns the cookies it earned.
func signIn(t *testing.T, ts *httptest.Server) []*http.Cookie {
	t.Helper()
	jar := &cookieJar{}
	start := noRedirect(t, jar, ts.URL+"/auth/google/start")
	if start.StatusCode != http.StatusSeeOther {
		t.Fatalf("start: %d, want a redirect", start.StatusCode)
	}
	next := start.Header.Get("Location")
	cb := noRedirect(t, jar, ts.URL+next)
	if cb.StatusCode != http.StatusSeeOther {
		t.Fatalf("callback: %d, want a redirect", cb.StatusCode)
	}
	return jar.all()
}

type cookieJar struct{ cookies []*http.Cookie }

func (j *cookieJar) all() []*http.Cookie { return j.cookies }

func (j *cookieJar) add(res *http.Response) {
	for _, c := range res.Cookies() {
		j.cookies = append(j.cookies, c)
	}
}

// noRedirect performs one request and does not follow the Location, because the redirect IS the
// thing under test.
func noRedirect(t *testing.T, jar *cookieJar, url string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	for _, c := range jar.cookies {
		req.AddCookie(c)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	jar.add(res)
	return res
}

// TestSignInRoundTrips is the contract the whole feature rests on: the flow ends with a cookie the
// server can verify, and /api/me reports the account the provider named.
func TestSignInRoundTrips(t *testing.T) {
	srv, ts := newFakeAuth(t)
	cookies := signIn(t, ts)

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/me", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("me: %v", err)
	}
	defer res.Body.Close()
	var me struct {
		Enabled  bool   `json:"enabled"`
		SignedIn bool   `json:"signedIn"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(res.Body).Decode(&me); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !me.Enabled || !me.SignedIn || me.Name != "Test Player" {
		t.Fatalf("/api/me = %+v", me)
	}
	if got := srv.auth.Count(); got != 1 {
		t.Fatalf("accounts on file: %d", got)
	}

	// The account survives a restart: the file is the source of truth.
	acct, ok := srv.auth.Get("fake-subject")
	if !ok || acct.CreatedAt.IsZero() {
		t.Fatalf("account not stored: %+v ok=%v", acct, ok)
	}
}

// TestStateIsSingleUseAndChecked keeps the CSRF rule honest: a state cannot be replayed, and a code
// without its state is refused.
func TestStateIsSingleUseAndChecked(t *testing.T) {
	_, ts := newFakeAuth(t)
	jar := &cookieJar{}
	start := noRedirect(t, jar, ts.URL+"/auth/google/start")
	loc := start.Header.Get("Location")
	if loc == "" {
		t.Fatal("start did not redirect")
	}
	first := noRedirect(t, jar, ts.URL+loc)
	if first.StatusCode != http.StatusSeeOther {
		t.Fatalf("first callback: %d", first.StatusCode)
	}
	replay := noRedirect(t, jar, ts.URL+loc)
	if replay.StatusCode == http.StatusSeeOther {
		t.Fatal("a replayed state was accepted")
	}
	missing := noRedirect(t, jar, ts.URL+"/auth/google/callback?code=fake:nope")
	if missing.StatusCode == http.StatusSeeOther {
		t.Fatal("a callback without a state was accepted")
	}
}

// TestRenameIsThePlayers is ADR-016 item 7: the provider sets the name once, and the player's own
// choice survives every later sign-in.
func TestRenameIsThePlayers(t *testing.T) {
	srv, ts := newFakeAuth(t)
	cookies := signIn(t, ts)

	rename := func(name string) *http.Response {
		body := strings.NewReader(`{"name":` + strconv_quote(name) + `}`)
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/me", body)
		req.Header.Set("Content-Type", "application/json")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("rename: %v", err)
		}
		return res
	}

	res := rename("  Kev   the   Commish with a very long name indeed  ")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("rename: %d", res.StatusCode)
	}
	res.Body.Close()
	acct, _ := srv.auth.Get("fake-subject")
	if acct.Name != "Kev the Commish with" {
		t.Fatalf("rename stored %q", acct.Name)
	}
	if res := rename("   "); res.StatusCode != http.StatusBadRequest {
		res.Body.Close()
		t.Fatalf("an empty rename was accepted: %d", res.StatusCode)
	}
	res.Body.Close()

	// A second sign-in must not undo the rename.
	signIn(t, ts)
	if acct, _ := srv.auth.Get("fake-subject"); acct.Name != "Kev the Commish with" {
		t.Fatalf("sign-in clobbered the player's name: %q", acct.Name)
	}
}

func strconv_quote(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

// TestSignedOutHostHasNoDoor pins the default: a host with no config answers /api/me with
// enabled:false and 404s the auth routes, so production is unchanged until the operator opts in.
func TestSignedOutHostHasNoDoor(t *testing.T) {
	srv, err := New(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { cleanupBounded(t, "close server", ts.Close) })
	t.Cleanup(func() { cleanupBounded(t, "flush writes", srv.FlushWrites) })
	t.Cleanup(func() { cleanupBounded(t, "stop bots", srv.store.StopBots) })

	res, err := http.Get(ts.URL + "/api/me")
	if err != nil {
		t.Fatalf("me: %v", err)
	}
	defer res.Body.Close()
	var me struct {
		Enabled bool `json:"enabled"`
	}
	json.NewDecoder(res.Body).Decode(&me)
	if me.Enabled {
		t.Fatal("/api/me claims sign-in is enabled on an unconfigured host")
	}
	start, err := http.Get(ts.URL + "/auth/google/start")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer start.Body.Close()
	if start.StatusCode != http.StatusNotFound {
		t.Fatalf("start on an unconfigured host: %d, want 404", start.StatusCode)
	}
}

// TestClampAccountName pins the layout limit and the rune rule.
func TestClampAccountName(t *testing.T) {
	cases := map[string]string{
		"  Kevin   MacLeod  ":   "Kevin MacLeod",
		"":                      "Player",
		"   ":                   "Player",
		"a\tb\nc":               "a b c",
		"li\u200bne":            "line",
		"Émile Zola":            "Émile Zola",
		strings.Repeat("x", 40): strings.Repeat("x", MaxAccountNameRunes),
		"名前がとても長いプレイヤーです": "名前がとても長いプレイヤーです",
	}
	for in, want := range cases {
		if got := ClampAccountName(in); got != want {
			t.Errorf("ClampAccountName(%q) = %q, want %q", in, got, want)
		}
	}
}
