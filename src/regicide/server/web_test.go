package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// /sounds/ carries the four Pixabay clips the manifest names and /sfx/ the 1.1.1 cue library; the 78
// archived refresh cues are in assets/sounds-archive/ and are served by nothing. The two served
// directories hold the same kind of static clip file, so a clip from either has to arrive with the
// same cache rule — and a clip directory is still not a listing.
func TestSoundClipsAreServedWithTheSFXCacheRule(t *testing.T) {
	srv := newTestServer(t)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { cleanupBounded(t, "close server", ts.Close) })

	// Read the rule off /sfx/ rather than restating it: the claim under test is that the two
	// directories agree, not that either one carries a particular number.
	sfx, err := http.Get(ts.URL + "/sfx/card_deal_01.ogg")
	if err != nil {
		t.Fatalf("GET /sfx/card_deal_01.ogg: %v", err)
	}
	sfx.Body.Close()
	if sfx.StatusCode != http.StatusOK {
		t.Fatalf("GET /sfx/card_deal_01.ogg: %d, want 200", sfx.StatusCode)
	}
	want := sfx.Header.Get("Cache-Control")
	if want == "" {
		t.Fatal("/sfx/ is served with no Cache-Control, so there is no rule for /sounds/ to match")
	}

	res, err := http.Get(ts.URL + "/sounds/track__victory-bell-fanfare.mp3")
	if err != nil {
		t.Fatalf("GET /sounds/track__victory-bell-fanfare.mp3: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /sounds/track__victory-bell-fanfare.mp3: %d, want 200 (the clip is committed but not served)", res.StatusCode)
	}
	if got := res.Header.Get("Cache-Control"); got != want {
		t.Fatalf("Cache-Control on /sounds/: %q, want the /sfx/ value %q", got, want)
	}

	// The directory itself must not be browsable, same as /img/ and /data/.
	dir, err := http.Get(ts.URL + "/sounds/")
	if err != nil {
		t.Fatalf("GET /sounds/: %v", err)
	}
	dir.Body.Close()
	if dir.StatusCode == http.StatusOK {
		t.Fatalf("GET /sounds/: %d, want a non-200 (the clip directory must not be browsable)", dir.StatusCode)
	}
}
