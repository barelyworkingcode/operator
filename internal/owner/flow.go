package owner

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
)

const flowTTL = 10 * time.Minute

// Flow states. A flow is open until endFlow, the only writer, moves it to exactly one terminal state:
// enrolled, logged_in or failed (the finish handler), expired (expireFlow), cancelled (WaitFlow).
// A second endFlow is a no-op.
const (
	FlowOpen      = "open"
	FlowEnrolled  = "enrolled"
	FlowLoggedIn  = "logged_in"
	FlowFailed    = "failed"
	FlowExpired   = "expired"
	FlowCancelled = "cancelled"
)

// FlowInfo is the answer of login.begin.
type FlowInfo struct {
	Flow      string `json:"flow"`
	Code      string `json:"code"`
	URL       string `json:"url"`
	ExpiresAt string `json:"expires_at"`
}

// FlowStatus is the answer of login.status and login.wait.
type FlowStatus struct {
	Flow      string `json:"flow"`
	State     string `json:"state"`
	Error     string `json:"error,omitempty"`
	ExpiresAt string `json:"expires_at"`
	// A finished login flow reports the login's own limits and, from login.wait only, its token.
	Token         string `json:"token,omitempty"`
	HardExpiresAt string `json:"hard_expires_at,omitempty"`
	// RecoveryCode is a new recovery code, from login.wait only and once: the first enrolment and a recovery end with one.
	RecoveryCode string `json:"recovery_code,omitempty"`
	// ReleaseGrant is set when a release_grant flow finishes logged_in.
	ReleaseGrant *ReleaseGrantStatus `json:"release_grant,omitempty"`
}

type loginState struct {
	storeMu sync.Mutex // serialises passkeys.json writes
	mu      sync.Mutex
	flows   map[string]*flow
	base    func() (rpID, origin string, ok bool)
}

type flow struct {
	id, code, origin string
	rpID             string       // the relying party id the ceremony binds to: localhost, or the node's tailnet name
	handler          http.Handler // set on a flow the page serves; nil on a flow with its own listener
	kind             string
	repo             string     // release_grant flows: cleaned abs path to git repo
	grant            LoginGrant // set before the flow ends logged_in
	recoveryHash     string     // recover flows: the hash of the code the flow began with
	bindGUID         string     // a shell's login flow: the session guid the node holds the login for
	pair             *AppPair   // an app pairing flow: the device its key is issued to
	device           string     // a peer login flow: the tailnet device its login is minted for
	newRecovery      string     // the code login.wait hands over once; in memory only
	userID           string
	expires          time.Time
	srv              *http.Server
	ln               net.Listener
	done             chan struct{}

	mu           sync.Mutex // guards the fields below
	challenge    string
	proposal     *ReleaseGrant
	releaseGrant *ReleaseGrantStatus
	state        string
	errMsg       string
}

func randString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("authz: random: %v", err))
	}
	return b64enc(b)
}

func b64enc(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func newCode() string {
	b := make([]byte, 5)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("authz: random: %v", err))
	}
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	return s[:4] + "-" + s[4:]
}

// SetFlowBase lets the page offer its HTTPS address for ceremonies: base returns the tailnet name as the RP ID and
// https://<name>[:port] as the origin, or ok=false while the page does not serve HTTPS.
func (m *Store) SetFlowBase(base func() (rpID, origin string, ok bool)) {
	m.login.mu.Lock()
	m.login.base = base
	m.login.mu.Unlock()
}

func (m *Store) tailnetBase() (rpID, origin string, ok bool) {
	m.login.mu.Lock()
	base := m.login.base
	m.login.mu.Unlock()
	if base == nil {
		return "", "", false
	}
	return base()
}

// sharedBase is the page's HTTPS address when a flow of kind can run there. A login needs a passkey made for that
// name; a node holding only localhost passkeys keeps the localhost flow for it.
func (m *Store) sharedBase(kind string) (rpID, origin string, ok bool) {
	if rpID, origin, ok = m.tailnetBase(); !ok {
		return "", "", false
	}
	if (kind == "login" || kind == "release_grant") && len(m.PasskeyIDsFor(rpID)) == 0 {
		return "", "", false
	}
	return rpID, origin, true
}

// ServeFlow answers /login/<code>[/options|/finish] for a flow the page serves, and reports whether the path was one.
func (m *Store) ServeFlow(w http.ResponseWriter, r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, "/login/")
	if !ok {
		return false
	}
	code, _, _ := strings.Cut(rest, "/")
	m.login.mu.Lock()
	var h http.Handler
	for _, f := range m.login.flows {
		if f.code == code && f.handler != nil {
			h = f.handler
		}
	}
	m.login.mu.Unlock()
	if h == nil {
		return false
	}
	h.ServeHTTP(w, r)
	return true
}

// BeginFlow starts an enrolment, a login, a recovery or a release grant: a ceremony page the node's HTTPS address serves, or a
// listener on 127.0.0.1 when the node has none (unless requireTailnet is set), until the flow ends. A recovery flow begins only with the right recovery code, which it never keeps.
func (m *Store) BeginFlow(kind, recoveryCode, repo string, requireTailnet bool) (FlowInfo, error) {
	return m.beginFlow(kind, recoveryCode, repo, requireTailnet, "", "", nil)
}

// BeginShellLogin starts a login for a terminal-adapter shell session. The tap records a login the node holds for
// that session's guid and hands out no token.
func (m *Store) BeginShellLogin(sessionGUID string) (FlowInfo, error) {
	if sessionGUID == "" {
		return FlowInfo{}, errors.New("a shell login needs the session's guid")
	}
	return m.beginFlow("login", "", "", true, sessionGUID, "", nil)
}

func (m *Store) beginFlow(kind, recoveryCode, repo string, requireTailnet bool, bindGUID, device string, pair *AppPair) (FlowInfo, error) {
	if kind != "enroll" && kind != "login" && kind != "recover" && kind != "release_grant" {
		return FlowInfo{}, &protocol.Error{Code: protocol.CodeBadParams, Message: `login.begin params are {"kind":"enroll"}, {"kind":"login"}, {"kind":"recover","recovery_code":"…"} or {"kind":"release_grant"}`}
	}
	if m.stateDir == "" {
		return FlowInfo{}, errors.New("this node has no state folder to keep a passkey in")
	}
	if (kind == "login" || kind == "release_grant") && !m.HoldsPasskey() {
		return FlowInfo{}, &protocol.Error{Code: protocol.CodeFailed, Message: "this node holds no passkey to log in with", Hint: "run: op owner login --enroll"}
	}
	var recoveryHash, resolvedRepo string
	if kind == "recover" {
		var ok bool
		if recoveryHash, ok = m.checkRecovery(recoveryCode); !ok {
			return FlowInfo{}, errBadRecovery
		}
	}
	if kind == "release_grant" {
		var err error
		if resolvedRepo, err = m.resolveReleaseGrantRepo(repo); err != nil {
			return FlowInfo{}, err
		}
	}
	f := &flow{kind: kind, repo: resolvedRepo, id: randString(8), code: newCode(), userID: randString(16), done: make(chan struct{}), state: FlowOpen, recoveryHash: recoveryHash,
		bindGUID: bindGUID, device: device, pair: pair, expires: m.clock().Add(flowTTL)}
	if rpID, origin, ok := m.sharedBase(kind); ok {
		f.rpID, f.origin = rpID, origin
		f.handler = m.flowHandler(f, strings.TrimPrefix(origin, "https://"))
	} else if requireTailnet {
		if rpID, _, ok := m.tailnetBase(); ok {
			return FlowInfo{}, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("no passkey is enrolled for %s", rpID), Hint: "run: op owner passkey"}
		}
		return FlowInfo{}, &protocol.Error{Code: protocol.CodeFailed, Message: "a session login needs the page served over tailnet HTTPS, not localhost", Hint: "run: op node up --page --tls"}
	} else {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return FlowInfo{}, fmt.Errorf("listen for the login page: %w", err)
		}
		host := fmt.Sprintf("localhost:%d", ln.Addr().(*net.TCPAddr).Port)
		f.ln, f.rpID, f.origin = ln, LocalRPID, "http://"+host
		f.srv = &http.Server{Handler: m.flowHandler(f, host), ReadHeaderTimeout: 10 * time.Second}
		go f.srv.Serve(ln)
	}
	expiryDone := f.done
	if pair != nil {
		expiryDone = nil // an uncollected pairing lives to its expiry, then is dropped
	}
	go m.afterExpiry(f.expires, expiryDone, nil, func() {
		m.endFlow(f, FlowExpired, "the code expired")
		if pair != nil {
			m.dropFlow(f.id)
		}
	})

	m.login.mu.Lock()
	if m.login.flows == nil {
		m.login.flows = map[string]*flow{}
	}
	m.login.flows[f.id] = f
	m.login.mu.Unlock()
	return FlowInfo{Flow: f.id, Code: f.code, URL: f.origin + "/login/" + f.code, ExpiresAt: f.expires.UTC().Format(time.RFC3339)}, nil
}

func (m *Store) flow(id string) (*flow, error) {
	m.login.mu.Lock()
	defer m.login.mu.Unlock()
	f := m.login.flows[id]
	if f == nil {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "no login flow " + id}
	}
	return f, nil
}

func (f *flow) status() FlowStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := FlowStatus{Flow: f.id, State: f.state, Error: f.errMsg, ExpiresAt: f.expires.UTC().Format(time.RFC3339)}
	if f.state == FlowLoggedIn {
		if f.kind == "release_grant" && f.releaseGrant != nil {
			st.ExpiresAt = f.releaseGrant.ExpiresAt
			st.ReleaseGrant = f.releaseGrant
		} else {
			st.ExpiresAt, st.HardExpiresAt = f.grant.ExpiresAt, f.grant.HardExpiresAt
		}
	}
	return st
}

// FlowStatus reports where a flow stands.
func (m *Store) FlowStatus(id string) (FlowStatus, error) {
	f, err := m.flow(id)
	if err != nil {
		return FlowStatus{}, err
	}
	return f.status(), nil
}

// WaitFlow blocks until the flow ends. A caller that goes away first cancels the flow.
func (m *Store) WaitFlow(ctx context.Context, id string) (FlowStatus, error) {
	f, err := m.flow(id)
	if err != nil {
		return FlowStatus{}, err
	}
	select {
	case <-f.done:
	case <-ctx.Done():
		m.endFlow(f, FlowCancelled, "the waiting op went away")
		m.dropFlow(id)
		return FlowStatus{}, ctx.Err()
	}
	m.dropFlow(id)
	st := f.status()
	if st.State == FlowLoggedIn {
		st.Token = f.grant.Token
	}
	f.mu.Lock()
	st.RecoveryCode, f.newRecovery = f.newRecovery, ""
	f.mu.Unlock()
	return st, nil
}

func (m *Store) dropFlow(id string) {
	m.login.mu.Lock()
	delete(m.login.flows, id)
	m.login.mu.Unlock()
}

// endFlow ends a flow once: the listener closes, a waiting op wakes, and the flow is dropped after its state is read.
func (m *Store) endFlow(f *flow, state, msg string) {
	f.mu.Lock()
	if f.state != FlowOpen {
		f.mu.Unlock()
		return
	}
	f.state, f.errMsg, f.challenge = state, msg, ""
	f.mu.Unlock()
	if f.ln != nil {
		f.ln.Close() // before done closes, so the port is shut when a waiter wakes
	}
	close(f.done)
	if f.srv != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if f.srv.Shutdown(ctx) != nil {
				f.srv.Close()
			}
		}()
	}
	_ = m.logger.Log(telemetry.Entry{Time: m.clock(), Level: "info", Msg: "login flow ended: " + state,
		Op: "authz.login", Status: state, Trace: telemetry.NewTrace()})
}

// BeginPeerLogin starts a login whose token is bound to the tailnet device that asked. It runs on the page's HTTPS
// address when the node serves a passkey ceremony there, else on the localhost listener.
func (m *Store) BeginPeerLogin(device string) (FlowInfo, error) {
	if device == "" {
		return FlowInfo{}, errors.New("a peer login needs the device it is minted for")
	}
	return m.beginFlow("login", "", "", false, "", device, nil)
}

// WaitPeerFlow is WaitFlow for a flow bound to device; any other flow is not found.
func (m *Store) WaitPeerFlow(ctx context.Context, id, device string) (FlowStatus, error) {
	f, err := m.flow(id)
	if err != nil || device == "" || f.device != device {
		return FlowStatus{}, &protocol.Error{Code: protocol.CodeNotFound, Message: "no login flow " + id}
	}
	return m.WaitFlow(ctx, id)
}
