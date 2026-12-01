package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// The two legal pages are load-bearing, not decoration: Google's consent screen links them, and a
// sign-in app whose policy URL 404s fails review. They are also the only place the product makes
// promises ABOUT the code, so they are held to the same standard as the rest of the site: served at
// a stable URL, linked to each other, and self-contained.
func TestLegalPagesAreServedAndLinked(t *testing.T) {
	srv, err := New(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { cleanupBounded(t, "close server", ts.Close) })
	t.Cleanup(func() { cleanupBounded(t, "flush writes", srv.FlushWrites) })

	pages := map[string]struct{ title, other string }{
		"/privacy": {"<title>Privacy policy", "terms"},
		"/terms":   {"<title>Terms of service", "privacy"},
	}
	for path, want := range pages {
		// Both spellings work: the stable URL the consent screen links, and the file it resolves to.
		for _, p := range []string{path, path + ".html"} {
			res, err := http.Get(ts.URL + p)
			if err != nil {
				t.Fatalf("GET %s: %v", p, err)
			}
			// io.ReadAll, not a single Read: one Read returns what has arrived, which for a long
			// page is a prefix — and a prefix is exactly how this test would pass on a page that
			// was truncated in the middle.
			page, _ := io.ReadAll(res.Body)
			res.Body.Close()

			if res.StatusCode != http.StatusOK {
				t.Fatalf("GET %s: %d, want 200", p, res.StatusCode)
			}
			if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
				t.Fatalf("GET %s: content type %q", p, res.Header.Get("Content-Type"))
			}
			if !strings.Contains(string(page), want.title) {
				t.Fatalf("GET %s: not the expected page (no %q)", p, want.title)
			}
			if !strings.Contains(string(page), `href="/`+want.other+`"`) {
				t.Fatalf("GET %s: does not link /%s", p, want.other)
			}
			// Self-contained by promise: no scripts, no third-party loads, no external fonts. A page
			// about privacy that phones home to render itself is a joke at the reader's expense, and
			// the policy says as much in its own words.
			for _, forbid := range []string{"<script", "https://fonts.", `<link rel="stylesheet" href="http`} {
				if strings.Contains(string(page), forbid) {
					t.Fatalf("GET %s: contains %q, but the policy promises no scripts and no third-party loads", p, forbid)
				}
			}
			if !strings.Contains(string(page), "mailto:") {
				t.Fatalf("GET %s: has no contact address", p)
			}
		}
	}
}

// Google's brand review reads the home page, not a modal sheet. The two policy links therefore have
// to be in the served HTML — a footer built by app.js after boot is invisible to the crawler that
// decides whether the app may be public. This test is the difference between "IT WORKS FOR ME" and
// "the reviewer can see it".
func TestHomePageLinksPoliciesInServedHTML(t *testing.T) {
	srv, err := New(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { cleanupBounded(t, "close server", ts.Close) })
	t.Cleanup(func() { cleanupBounded(t, "flush writes", srv.FlushWrites) })

	res, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	html := string(page)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /: %d", res.StatusCode)
	}
	for _, want := range []string{`<a href="/privacy">Privacy</a>`, `<a href="/terms">Terms</a>`} {
		if !strings.Contains(html, want) {
			t.Errorf("home page does not contain %s; Google's brand review requires the policy links in the page", want)
		}
	}
	// And the name the brand review matches against must be on the page too.
	if !strings.Contains(html, "<title>Regicide</title>") {
		t.Error("home page title is not exactly the app name Google verifies")
	}
}

// The privacy policy makes two claims, and this test covers exactly the half that OUR markup owns:
// every asset the page references is same-origin. The other half — Cloudflare's page-view beacon,
// which the edge injects and we cannot remove — is disclosed in the policy by name and is checked
// from the live host by the in-page smoke (`perf.noExternalRequests` allowing that one origin).
//
// A test here cannot see the edge: it fetches the httptest server, which Cloudflare never touches.
// That was learned the hard way — a curl probe without browser headers misses the injection and
// says the beacon is gone. Do not "verify" the edge from Go; verify it with a browser.
func TestHomePageAssetsAreSameOrigin(t *testing.T) {
	srv, err := New(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { cleanupBounded(t, "close server", ts.Close) })
	t.Cleanup(func() { cleanupBounded(t, "flush writes", srv.FlushWrites) })

	res, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	html := string(page)
	for _, need := range []string{`src="/v/`, `href="/v/`} {
		if !strings.Contains(html, need) {
			t.Fatalf("home page lost %s", need)
		}
	}
	// Every fetched asset must be same-origin: a "//" or "http" in a src/href is a third party.
	for _, bad := range []string{`src="http`, `src="//`, `href="http`, `href="//`} {
		if strings.Contains(html, bad) {
			t.Errorf("home page loads a third-party asset (%s); the privacy policy says it loads none", bad)
		}
	}
}

// TestShellAsksForBuildScopedAssets is the guard against the cache-pairing bug that reached staging:
// a browser held an old app.js (Cloudflare rewrote our no-cache to max-age=14400 for .js) and ran it
// against a fresh index.html, which left the page with no working menus.
//
// The shell must therefore name its assets by build, that build must resolve, and a different build
// must not.
func TestShellAsksForBuildScopedAssets(t *testing.T) {
	srv, err := New(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { cleanupBounded(t, "close server", ts.Close) })
	t.Cleanup(func() { cleanupBounded(t, "flush writes", srv.FlushWrites) })

	res, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	html := string(page)

	asset := regexp.MustCompile(`/v/([0-9a-f]{12})/app.js`).FindStringSubmatch(html)
	if asset == nil {
		t.Fatalf("the shell does not ask for a build-scoped app.js:\n%s", html[:400])
	}
	if !strings.Contains(html, "/v/"+asset[1]+"/style.css") {
		t.Error("the stylesheet is not build-scoped")
	}
	if res, err := http.Get(ts.URL + "/v/" + asset[1] + "/app.js"); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("the shell's own build does not resolve: %v %v", err, res)
	} else {
		res.Body.Close()
	}
	if res, err := http.Get(ts.URL + "/v/000000000000/app.js"); err != nil || res.StatusCode != http.StatusNotFound {
		t.Fatalf("a foreign build answered with %v, want 404", res.StatusCode)
	} else {
		res.Body.Close()
	}
}

// F14: what /privacy discloses about the Cloudflare beacon and what the response header permits must agree.
// The header used to be `script-src 'self'`, which blocks the beacon the policy says runs -- a false statement
// on the page Google reviews, and silently dead analytics.
func TestCSPAllowsExactlyWhatThePolicyDiscloses(t *testing.T) {
	srv, err := New(Options{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { cleanupBounded(t, "close server", ts.Close) })
	res, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	res.Body.Close()
	csp := res.Header.Get("Content-Security-Policy")
	for _, want := range []string{
		"script-src 'self' https://static.cloudflareinsights.com",
		"connect-src 'self' https://cloudflareinsights.com",
	} {
		if !strings.Contains(csp, want) {
			t.Fatalf("the CSP does not permit %q: %s", want, csp)
		}
	}
	// And nothing else: the disclosure says the beacon is the one script that is not ours.
	if n := strings.Count(csp, "https://"); n != 2 {
		t.Fatalf("the CSP names %d external origins, want the beacon's 2: %s", n, csp)
	}
	// The page has to keep making the claim the header now supports.
	page, err := http.Get(ts.URL + "/privacy")
	if err != nil {
		t.Fatalf("GET /privacy: %v", err)
	}
	defer page.Body.Close()
	body, _ := io.ReadAll(page.Body)
	if !strings.Contains(string(body), "static.cloudflareinsights.com") &&
		!strings.Contains(string(body), "Cloudflare") {
		t.Fatal("/privacy no longer discloses the Cloudflare beacon the CSP now permits")
	}
}
