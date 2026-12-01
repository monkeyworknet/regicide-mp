package server

// Sign-in (ADR-016): optional Google OIDC, an account row per `sub`, and a signed cookie that
// carries the identity. Everything here is inert unless the operator configures it — a host with
// no client id behaves exactly as it did before accounts existed, which is what lets production
// keep running without auth while staging proves it.
//
// Three rules from the design decide the shape of this file:
//   - sign-in is optional, so no route here is required for playing;
//   - the account binds at creation, so there is no "claim this run" path anywhere;
//   - the display name comes from the provider ONCE, and a later sign-in never overwrites the
//     player's own choice (the pattern proven in the pool project).

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// AuthConfig is what the host has to provide. An empty ClientID means sign-in is off.
type AuthConfig struct {
	ClientID     string
	ClientSecret string
	RedirectURL  string
	// SessionKey signs the identity cookie. Generated at startup when unset, which invalidates
	// every session on restart — acceptable, and better than a predictable key.
	SessionKey []byte
	// Fake turns the provider into a local stub: /auth/google/start signs in immediately as a fixed
	// account. Staging and tests only. Nothing refuses it automatically -- the fix is that production
	// simply does not set REGICIDE_AUTH_FAKE, and the switch is documented as a staging tool in
	// docs/AUTH-SETUP-GOOGLE.md rather than trusted to a runtime check that never existed.
	Fake bool
	// Insecure permits a Secure-less cookie for a plain http staging host. Off unless asked.
	Insecure bool
}

// EnvAuthConfig reads the operator's environment file's keys from the environment. The file itself
// is loaded by main (mode 600, outside the repo); this only names what it must contain.
func EnvAuthConfig() AuthConfig {
	fake := os.Getenv("REGICIDE_AUTH_FAKE") == "1"
	cfg := AuthConfig{
		ClientID:     strings.TrimSpace(os.Getenv("REGICIDE_OAUTH_CLIENT_ID")),
		ClientSecret: strings.TrimSpace(os.Getenv("REGICIDE_OAUTH_CLIENT_SECRET")),
		RedirectURL:  strings.TrimSpace(os.Getenv("REGICIDE_OAUTH_REDIRECT")),
		Fake:         fake,
		Insecure:     os.Getenv("REGICIDE_AUTH_INSECURE") == "1",
	}
	if raw := strings.TrimSpace(os.Getenv("REGICIDE_SESSION_KEY")); raw != "" {
		if key, err := base64.StdEncoding.DecodeString(raw); err == nil && len(key) >= 16 {
			cfg.SessionKey = key
		}
	}
	return cfg
}

// Enabled reports whether sign-in can work at all.
func (c AuthConfig) Enabled() bool {
	if c.Fake {
		return true
	}
	return c.ClientID != "" && c.ClientSecret != "" && c.RedirectURL != ""
}

// Account is one signed-in person. The email is deliberately absent: nothing in the product needs
// it, and ADR-016 says not to keep it.
type StatRow struct {
	Games  int `json:"games"`
	Wins   int `json:"wins"`
	Losses int `json:"losses"`
	Gold   int `json:"gold"`
	Silver int `json:"silver"`
	Bronze int `json:"bronze"`
}
type AccountStats struct {
	Solo  StatRow `json:"solo"`
	TwoP  StatRow `json:"twoP"`
	Three StatRow `json:"threeP"`
	Four  StatRow `json:"fourP"`
	Other StatRow `json:"other"`
}

// The account file keeps medals as integers. The dash is a WIRE convention (ADR-016): 0 cannot be told
// from "finished three solo games with no medal yet", so non-solo rows print "-" on the way out. Rendering
// it in MarshalJSON wrote "gold":"-" into accounts.json, and the loader -- which reads ints -- refused the
// file, so one sign-in followed by a restart took the server down.

// UnmarshalJSON tolerates the dash a broken build once wrote into this file. accounts.json is the one
// thing the server cannot start without, so a value it cannot parse must degrade to 0 rather than brick
// the process: the field is a medal count, and a lost medal is survivable where a dead server is not.
func (r *StatRow) UnmarshalJSON(b []byte) error {
	type plain StatRow
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	out := plain{}
	num := func(key string) int {
		v, ok := raw[key]
		if !ok {
			return 0
		}
		var n int
		if err := json.Unmarshal(v, &n); err == nil {
			return n
		}
		return 0 // "-" and anything else unreadable count as none
	}
	out.Games = num("games")
	out.Wins = num("wins")
	out.Losses = num("losses")
	out.Gold = num("gold")
	out.Silver = num("silver")
	out.Bronze = num("bronze")
	*r = StatRow(out)
	return nil
}

type Account struct {
	Sub         string       `json:"sub"`
	Name        string       `json:"name"`
	Avatar      string       `json:"avatar,omitempty"`
	Stats       AccountStats `json:"stats,omitempty"`
	CountedRuns []int64      `json:"countedRuns,omitempty"`
	CreatedAt   time.Time    `json:"createdAt"`
	UpdatedAt   time.Time    `json:"updatedAt"`
}

// MaxAccountNameRunes is the player-facing limit, and it is a LAYOUT limit: the hall's row has to
// hold a name on a 360 px phone. It is deliberately different from any database limit, and
// over-length input is clamped rather than refused — a long name is a name, not an attack.
const MaxAccountNameRunes = 20

// Auth carries the sign-in state: the config, the account file, and the in-flight OAuth states.
type Auth struct {
	cfg    AuthConfig
	dir    string
	log    Logger
	now    func() time.Time
	client *http.Client

	mu       sync.Mutex
	accounts map[string]Account
	states   map[string]pendingAuth
}

// pendingAuth is one in-flight authorization: the PKCE verifier and when it expires.
type pendingAuth struct {
	verifier string
	expires  time.Time
}

// Logger is the tiny shape Auth needs, so this file does not import log in its tests.
type Logger interface {
	Printf(format string, args ...any)
}

// NewAuth loads the account file. A corrupt file is an error: silently starting with no accounts
// would make every signed-in player look signed out.
func NewAuth(cfg AuthConfig, dir string, logf Logger) (*Auth, error) {
	if len(cfg.SessionKey) == 0 {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("auth: session key: %w", err)
		}
		cfg.SessionKey = key
	}
	a := &Auth{
		cfg: cfg, dir: dir, log: logf, now: time.Now,
		client:   &http.Client{Timeout: 10 * time.Second},
		accounts: map[string]Account{},
		states:   map[string]pendingAuth{},
	}
	if err := a.load(); err != nil {
		return nil, err
	}
	return a, nil
}

// Enabled reports whether sign-in is configured.
func (a *Auth) Enabled() bool { return a != nil && a.cfg.Enabled() }

func (a *Auth) path() string { return filepath.Join(a.dir, "accounts.json") }

type accountsFile struct {
	SchemaVersion int                `json:"schemaVersion"`
	Accounts      map[string]Account `json:"accounts"`
}

func (a *Auth) load() error {
	raw, err := os.ReadFile(a.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("auth: reading accounts: %w", err)
	}
	var file accountsFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("auth: accounts.json is not readable: %w", err)
	}
	if file.Accounts != nil {
		a.accounts = file.Accounts
	}
	return nil
}

func (a *Auth) saveLocked() error {
	file := accountsFile{SchemaVersion: 1, Accounts: a.accounts}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(a.path(), append(raw, '\n'))
}

// ---------------------------------------------------------------- accounts

// Upsert records a provider identity at creation and updates only the avatar afterwards. The NAME
// is set once: a rename is the player's, and a later sign-in must never undo it.
func (a *Auth) Upsert(sub, name, avatar string) (Account, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now().UTC()
	acct, found := a.accounts[sub]
	if !found {
		acct = Account{Sub: sub, Name: ClampAccountName(name), Avatar: avatar, CreatedAt: now, UpdatedAt: now}
	} else {
		acct.Avatar = avatar
		acct.UpdatedAt = now
	}
	before, existed := a.accounts[sub]
	a.accounts[sub] = acct
	if err := a.saveLocked(); err != nil {
		// Same rollback RecordStats does: without it the account lived in memory while the callback told
		// the player it was not saved, and a restart erased a session bound to it (C10).
		if existed {
			a.accounts[sub] = before
		} else {
			delete(a.accounts, sub)
		}
		return Account{}, err
	}
	return acct, nil
}

// Rename applies the player's own choice.
func (a *Auth) Rename(sub, name string) (Account, error) {
	// Empty is refused on an EDIT, even though ClampAccountName falls back to "Player" for a
	// provider that sends nothing: the fallback is for a name nobody chose, not for a player who
	// deliberately cleared the field.
	if strings.TrimSpace(name) == "" {
		return Account{}, errors.New("a name cannot be empty")
	}
	clean := ClampAccountName(name)
	a.mu.Lock()
	defer a.mu.Unlock()
	acct, ok := a.accounts[sub]
	if !ok {
		return Account{}, errors.New("no such account")
	}
	before := acct
	acct.Name = clean
	acct.UpdatedAt = a.now().UTC()
	a.accounts[sub] = acct
	if err := a.saveLocked(); err != nil {
		a.accounts[sub] = before // the rename did not reach the disk, so it must not survive in memory (C10)
		return Account{}, err
	}
	return acct, nil
}

// Get returns one account.
func (a *Auth) Get(sub string) (Account, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	acct, ok := a.accounts[sub]
	return acct, ok
}

// Count is the number of accounts, for the health line.
func (a *Auth) Count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.accounts)
}

// ClampAccountName trims, collapses internal whitespace, and cuts to the layout limit in RUNES so
// a multi-byte name is never sliced in half. Any script is allowed: a name is a name.
func ClampAccountName(name string) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(name)), " ")
	// Control and format characters would render as nothing or reorder the row.
	clean = strings.Map(func(r rune) rune {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == 0x200b || r == 0xfeff {
			return -1
		}
		return r
	}, clean)
	r := []rune(clean)
	if len(r) > MaxAccountNameRunes {
		clean = strings.TrimSpace(string(r[:MaxAccountNameRunes]))
	}
	if clean == "" {
		return "Player"
	}
	return clean
}

// ---------------------------------------------------------------- cookie

type identity struct {
	Sub    string `json:"sub"`
	Name   string `json:"name"`
	Avatar string `json:"avatar,omitempty"`
	Exp    int64  `json:"exp"`
}

const identityCookie = "regicide_acct"

func (a *Auth) sign(payload []byte) []byte {
	mac := hmac.New(sha256.New, a.cfg.SessionKey)
	mac.Write(payload)
	return mac.Sum(nil)
}

// SetIdentity writes the identity cookie. Secure is on unless the host is explicitly plain http;
// behind Cloudflare the request arrives as http, so the proxy header decides.
func (a *Auth) SetIdentity(w http.ResponseWriter, r *http.Request, acct Account) {
	payload, err := json.Marshal(identity{Sub: acct.Sub, Name: acct.Name, Avatar: acct.Avatar, Exp: a.now().Add(30 * 24 * time.Hour).Unix()})
	if err != nil {
		return
	}
	value := base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(a.sign(payload))
	http.SetCookie(w, &http.Cookie{
		Name:     identityCookie,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   a.secure(r),
		MaxAge:   30 * 24 * 60 * 60,
	})
}

func (a *Auth) ClearIdentity(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: identityCookie, Value: "", Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: a.secure(r), MaxAge: -1,
	})
}

func (a *Auth) secure(r *http.Request) bool {
	if a.cfg.Insecure {
		return false
	}
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// Identity reads and verifies the cookie. A tampered or expired cookie is simply not signed in.
func (a *Auth) Identity(r *http.Request) (Account, bool) {
	cookie, err := r.Cookie(identityCookie)
	if err != nil || cookie.Value == "" {
		return Account{}, false
	}
	parts := strings.SplitN(cookie.Value, ".", 2)
	if len(parts) != 2 {
		return Account{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Account{}, false
	}
	mac, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(mac, a.sign(payload)) {
		return Account{}, false
	}
	var id identity
	if err := json.Unmarshal(payload, &id); err != nil || id.Sub == "" {
		return Account{}, false
	}
	if a.now().Unix() > id.Exp {
		return Account{}, false
	}
	// The file is the source of truth for the name: a rename in one tab must show in the next.
	if acct, ok := a.Get(id.Sub); ok {
		return acct, true
	}
	return Account{Sub: id.Sub, Name: id.Name, Avatar: id.Avatar}, true
}

// ---------------------------------------------------------------- OAuth flow

const (
	googleAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL = "https://oauth2.googleapis.com/token"
	googleInfoURL  = "https://openidconnect.googleapis.com/v1/userinfo"
	stateCookie    = "regicide_oauth"
	stateTTL       = 10 * time.Minute
)

// HandleStart begins the dance: a random state, a PKCE verifier, and a redirect to Google.
func (a *Auth) HandleStart(w http.ResponseWriter, r *http.Request) {
	if !a.Enabled() {
		http.NotFound(w, r)
		return
	}
	state, verifier, err := randomPair()
	if err != nil {
		http.Error(w, "could not start sign-in", http.StatusInternalServerError)
		return
	}
	a.mu.Lock()
	a.states[state] = pendingAuth{verifier: verifier, expires: a.now().Add(stateTTL)}
	a.mu.Unlock()

	if a.cfg.Fake {
		// Staging: skip the provider entirely. The callback still has to be the real one, so the
		// same state and cookie path is exercised.
		http.Redirect(w, r, "/auth/google/callback?state="+url.QueryEscape(state)+"&code="+url.QueryEscape("fake:"+state), http.StatusSeeOther)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name: stateCookie, Value: state, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: a.secure(r), MaxAge: int(stateTTL.Seconds()),
	})
	q := url.Values{}
	q.Set("client_id", a.cfg.ClientID)
	q.Set("redirect_uri", a.cfg.RedirectURL)
	q.Set("response_type", "code")
	q.Set("scope", "openid email profile")
	q.Set("state", state)
	q.Set("code_challenge", codeChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	q.Set("prompt", "select_account")
	http.Redirect(w, r, googleAuthURL+"?"+q.Encode(), http.StatusSeeOther)
}

// HandleCallback finishes it: verify the state, exchange the code, record the account, set the
// cookie, and land back on the menu.
func (a *Auth) HandleCallback(w http.ResponseWriter, r *http.Request) {
	if !a.Enabled() {
		http.NotFound(w, r)
		return
	}
	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	pending, ok := a.consumeState(state)
	if !ok {
		http.Error(w, "sign-in session expired", http.StatusBadRequest)
		return
	}
	if !a.cfg.Fake {
		cookie, err := r.Cookie(stateCookie)
		if err != nil || cookie.Value != state {
			// The cookie is what binds this browser to this state; without it, a code in a URL
			// could be replayed into another browser.
			http.Error(w, "sign-in session does not match", http.StatusBadRequest)
			return
		}
	}
	if code == "" {
		http.Error(w, "sign-in was cancelled", http.StatusBadRequest)
		return
	}

	info, err := a.identify(r, code, pending.verifier)
	if err != nil {
		a.log.Printf("auth: sign-in failed: %v", err)
		http.Error(w, "sign-in failed", http.StatusBadGateway)
		return
	}
	acct, err := a.Upsert(info.Sub, info.Name, info.Avatar)
	if err != nil {
		a.log.Printf("auth: saving account: %v", err)
		http.Error(w, "could not save your account", http.StatusInternalServerError)
		return
	}
	a.SetIdentity(w, r, acct)
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: "", Path: "/", HttpOnly: true, MaxAge: -1, Secure: a.secure(r)})
	http.Redirect(w, r, "/?_signedin=1", http.StatusSeeOther)
}

// HandleSignOut clears the cookie. The account stays: signing out is not deleting.
func (a *Auth) HandleSignOut(w http.ResponseWriter, r *http.Request) {
	if !a.Enabled() {
		http.NotFound(w, r)
		return
	}
	a.ClearIdentity(w, r)
	if r.Header.Get("Accept") == "application/json" {
		writeJSON(w, http.StatusOK, map[string]any{"signedIn": false})
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *Auth) consumeState(state string) (pendingAuth, bool) {
	if state == "" {
		return pendingAuth{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	pending, ok := a.states[state]
	delete(a.states, state) // single use, whatever happens next
	if !ok || a.now().After(pending.expires) {
		return pendingAuth{}, false
	}
	return pending, true
}

type providerInfo struct {
	Sub    string `json:"sub"`
	Name   string `json:"name"`
	Email  string `json:"email"`
	Avatar string `json:"picture"`
}

// identify turns an authorization code into an identity. The fake provider answers locally; the
// real one trades the code at Google and reads the userinfo endpoint.
func (a *Auth) identify(r *http.Request, code, verifier string) (providerInfo, error) {
	if a.cfg.Fake {
		if !strings.HasPrefix(code, "fake:") {
			return providerInfo{}, errors.New("fake provider got a foreign code")
		}
		return providerInfo{Sub: "fake-subject", Name: "Test Player", Avatar: ""}, nil
	}
	form := url.Values{}
	form.Set("client_id", a.cfg.ClientID)
	form.Set("client_secret", a.cfg.ClientSecret)
	form.Set("code", code)
	form.Set("code_verifier", verifier)
	form.Set("grant_type", "authorization_code")
	form.Set("redirect_uri", a.cfg.RedirectURL)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, googleTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return providerInfo{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := a.client.Do(req)
	if err != nil {
		return providerInfo{}, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if res.StatusCode != http.StatusOK {
		return providerInfo{}, fmt.Errorf("token endpoint %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		return providerInfo{}, errors.New("token endpoint returned no access token")
	}
	infoReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, googleInfoURL, nil)
	if err != nil {
		return providerInfo{}, err
	}
	infoReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	infoRes, err := a.client.Do(infoReq)
	if err != nil {
		return providerInfo{}, err
	}
	defer infoRes.Body.Close()
	infoBody, _ := io.ReadAll(io.LimitReader(infoRes.Body, 1<<16))
	if infoRes.StatusCode != http.StatusOK {
		return providerInfo{}, fmt.Errorf("userinfo endpoint %d", infoRes.StatusCode)
	}
	var info providerInfo
	if err := json.Unmarshal(infoBody, &info); err != nil {
		return providerInfo{}, err
	}
	if info.Sub == "" {
		return providerInfo{}, errors.New("userinfo carried no subject")
	}
	return info, nil
}

func randomPair() (state, verifier string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	verifierRaw := make([]byte, 32)
	if _, err := rand.Read(verifierRaw); err != nil {
		return "", "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), base64.RawURLEncoding.EncodeToString(verifierRaw), nil
}

func codeChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// nameOf is a small helper for the API's JSON: an empty name is still a name the player sees.
func nameOf(acct Account) string {
	if strings.TrimSpace(acct.Name) == "" {
		return "Player"
	}
	return acct.Name
}

// Stats returns the stats block for an account (zero value if none).
func (a *Auth) Stats(sub string) (AccountStats, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	acct, ok := a.accounts[sub]
	if !ok {
		return AccountStats{}, false
	}
	return acct.Stats, true
}

// RecordStats applies one finished run to an account's stats block. row is one of
// "solo","twoP","threeP","fourP","other". win indicates table result for a present
// human seat. medal is the jester count for a solo win (1 silver, 0 gold, 2 bronze) and is ignored for
// every other row, because medals are a solo figure (ADR-016).
// maxCountedRuns bounds the idempotency memory each account carries.
const maxCountedRuns = 512

func (a *Auth) RecordStats(sub, row string, win bool, medal int, runID int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	acct, ok := a.accounts[sub]
	if !ok {
		return errors.New("no such account")
	}
	// Work on a copy and commit only if the file write succeeds. Mutating in place and saving afterwards
	// meant a failed save left the account counted in memory with the run already marked Counted by the
	// caller -- so the game was lost for good, and the only trace was a log line.
	before := acct
	acct.CountedRuns = append([]int64(nil), acct.CountedRuns...)
	for _, r := range acct.CountedRuns {
		if r == runID {
			return nil
		}
	}
	acct.CountedRuns = append(acct.CountedRuns, runID)
	// Run ids only ever grow, so a retry can only be one of the most recent. Keeping every id made the
	// account file grow with every game and made each finish scan the whole list before rewriting it.
	if len(acct.CountedRuns) > maxCountedRuns {
		acct.CountedRuns = append([]int64(nil), acct.CountedRuns[len(acct.CountedRuns)-maxCountedRuns:]...)
	}
	var r *StatRow
	switch row {
	case "solo":
		r = &acct.Stats.Solo
	case "twoP":
		r = &acct.Stats.TwoP
	case "threeP":
		r = &acct.Stats.Three
	case "fourP":
		r = &acct.Stats.Four
	case "other":
		r = &acct.Stats.Other
	default:
		return errors.New("bad row")
	}
	r.Games++
	if win {
		r.Wins++
	} else {
		r.Losses++
	}
	if win && row == "solo" {
		switch medal {
		case 0:
			r.Gold++
		case 1:
			r.Silver++
		case 2:
			r.Bronze++
		}
	}
	a.accounts[sub] = acct
	if err := a.saveLocked(); err != nil {
		a.accounts[sub] = before
		return err
	}
	return nil
}
