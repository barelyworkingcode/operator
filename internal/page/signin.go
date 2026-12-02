package page

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"encoding/json"
	"io"

	"barelyworkingcode/operator/internal/secret"
)

const (
	// KeySecret is the store secret that holds the page key.
	KeySecret  = "page-key"
	cookieName = "op_page"
	keyParam   = "key"
)

// SignIn decides who may use the page.
type SignIn interface {
	// Allow reports whether r may use the page; a key in the URL also gives a cookie to set.
	Allow(r *http.Request) (ok bool, set *http.Cookie)
}

// keySignIn admits the holder of the store's page key, in the URL or in the cookie. It reads the key
// at each request, so a new key ends the old one at once. Once retired reports true it admits no one:
// the node serves HTTPS and holds a passkey, or the request came over HTTPS.
type keySignIn struct {
	store   secret.Store
	retired func() bool
}

func (k keySignIn) Allow(r *http.Request) (bool, *http.Cookie) {
	if k.retired != nil && k.retired() {
		return false, nil
	}
	key, err := k.store.Get(KeySecret)
	if err != nil || key == "" {
		return false, nil
	}
	if given := r.URL.Query().Get(keyParam); given != "" {
		if !equal(given, key) {
			return false, nil
		}
		return true, &http.Cookie{
			Name: cookieName, Value: cookieValue(key), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
			MaxAge: 365 * 24 * 3600, Expires: time.Now().Add(365 * 24 * time.Hour),
		}
	}
	if c, err := r.Cookie(cookieName); err == nil && equal(c.Value, cookieValue(key)) {
		return true, nil
	}
	return false, nil
}

// cookieValue derives the cookie from the key, so the browser never holds the key itself and a new key
// ends the old cookie. The one deliberate exception is the signed-in manifest, whose start_url carries the key.
func cookieValue(key string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte("op-page-cookie"))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// mintKey returns the stored key, or stores a new one when none exists or fresh is set.
func mintKey(store secret.Store, fresh bool) (string, error) {
	if !fresh {
		key, err := store.Get(KeySecret)
		if err == nil && key != "" {
			return key, nil
		}
		if err != nil && !errors.Is(err, secret.ErrNotFound) {
			return "", err
		}
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("make a page key: %w", err)
	}
	key := base64.RawURLEncoding.EncodeToString(b[:])
	if err := store.Put(KeySecret, key); err != nil {
		return "", err
	}
	return key, nil
}

const (
	// SessionSecret is the store secret that keys the passkey cookie. It is neither the page key nor the boot key.
	SessionSecret = "page-session-key"
	passkeyCookie = "op_page_s"
	challengeTTL  = 2 * time.Minute
	maxChallenges = 32
	maxSigninBody = 64 << 10
)

// PasskeyVerifier is the node's passkey check, as the page sees it.
type PasskeyVerifier interface {
	PasskeyIDsFor(rpID string) []string
	VerifyAssertion(body []byte, challenge, rpID, origin string) error
}

// passkeySignIn admits the holder of the cookie a verified assertion earned. Its value is an HMAC under a secret
// kept in the store, so it outlives a node restart and ends only when that secret goes.
type passkeySignIn struct {
	store    secret.Store
	verifier PasskeyVerifier

	mu sync.Mutex
	ch challenges
}

func (p *passkeySignIn) Allow(r *http.Request) (bool, *http.Cookie) {
	c, err := r.Cookie(passkeyCookie)
	if err != nil {
		return false, nil
	}
	key, err := p.store.Get(SessionSecret)
	if err != nil || key == "" {
		return false, nil
	}
	return equal(c.Value, sessionCookieValue(key)), nil
}

// issue returns the cookie of a verified sign-in, minting the session secret at the first one.
func (p *passkeySignIn) issue() (*http.Cookie, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key, err := p.store.Get(SessionSecret)
	if err != nil && !errors.Is(err, secret.ErrNotFound) {
		return nil, err
	}
	if key == "" {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, fmt.Errorf("make a page session key: %w", err)
		}
		key = base64.RawURLEncoding.EncodeToString(b[:])
		if err := p.store.Put(SessionSecret, key); err != nil {
			return nil, err
		}
	}
	return &http.Cookie{Name: passkeyCookie, Value: sessionCookieValue(key), Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: 365 * 24 * 3600, Expires: time.Now().Add(365 * 24 * time.Hour)}, nil
}

func sessionCookieValue(key string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte("op-page-passkey-cookie"))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// challenges are one-shot random tokens. scope binds a token to what it may answer: "" for a sign-in, the ask id for an ask.
type challenges struct {
	mu      sync.Mutex
	pending map[string]challenge
}

type challenge struct {
	scope string
	exp   time.Time
}

// issue returns a new token, or "" when the random source fails or too many are open.
func (c *challenges) issue(scope string) string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	t, now := base64.RawURLEncoding.EncodeToString(b[:]), time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		c.pending = map[string]challenge{}
	}
	for k, v := range c.pending {
		if now.After(v.exp) {
			delete(c.pending, k)
		}
	}
	if len(c.pending) >= maxChallenges {
		return ""
	}
	c.pending[t] = challenge{scope: scope, exp: now.Add(challengeTTL)}
	return t
}

// spend removes the token and reports whether it was open, in time and for scope.
func (c *challenges) spend(token, scope string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.pending[token]
	delete(c.pending, token)
	return ok && v.scope == scope && time.Now().Before(v.exp)
}

// finishChallenge reads a finish request's body and the challenge its clientDataJSON names.
func finishChallenge(r *http.Request) (body []byte, challenge string, err error) {
	body, err = io.ReadAll(io.LimitReader(r.Body, maxSigninBody))
	var a struct {
		ClientDataJSON string `json:"clientDataJSON"`
	}
	var cd struct {
		Challenge string `json:"challenge"`
	}
	if err == nil {
		err = json.Unmarshal(body, &a)
	}
	if err == nil {
		var raw []byte
		if raw, err = base64.RawURLEncoding.DecodeString(a.ClientDataJSON); err == nil {
			err = json.Unmarshal(raw, &cd)
		}
	}
	return body, cd.Challenge, err
}

// eitherSignIn admits whoever any of its methods admits; the first to set a cookie sets it.
type eitherSignIn []SignIn

func (e eitherSignIn) Allow(r *http.Request) (bool, *http.Cookie) {
	for _, s := range e {
		if ok, set := s.Allow(r); ok {
			return true, set
		}
	}
	return false, nil
}

// serveSignIn answers the sign-in screen's own requests, which need no sign-in, and reports whether it did.
// The ceremony runs only on a host the Host policy allows: a passkey is bound to the host name it was made at.
func (s *Service) serveSignIn(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/static/signin.js" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		serveFile(w, r, "signin.js")
		return true
	}
	if s.pk == nil || r.Method != http.MethodPost || (r.URL.Path != "/signin/options" && r.URL.Path != "/signin/finish") {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	pol := s.hostPolicy()
	rpID, origin, ok := pol.resolve(r.Host, r.TLS != nil)
	if !ok {
		refuseHost(w, pol, r)
		return true
	}
	if r.URL.Path == "/signin/options" {
		c := s.pk.ch.issue("")
		if c == "" {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many sign-ins open; try again shortly"})
			return true
		}
		allow := []map[string]string{}
		for _, id := range s.pk.verifier.PasskeyIDsFor(rpID) {
			allow = append(allow, map[string]string{"type": "public-key", "id": id})
		}
		writeJSON(w, http.StatusOK, map[string]any{"mode": "get", "challenge": c, "rpId": rpID, "allowCredentials": allow})
		return true
	}
	body, challenge, err := finishChallenge(r)
	if err != nil || !s.pk.ch.spend(challenge, "") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no open challenge: ask for options first"})
		return true
	}
	if err := s.pk.verifier.VerifyAssertion(body, challenge, rpID, origin); err != nil {
		s.log("warn", "page.signin", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return true
	}
	c, err := s.pk.issue()
	if err != nil {
		s.log("error", "page.signin", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not keep the sign-in"})
		return true
	}
	s.log("info", "page.signin", nil)
	markSecure(c, r)
	http.SetCookie(w, c)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
