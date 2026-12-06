package owner

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"barelyworkingcode/operator/internal/authz"
)

const (
	loginIdle = 15 * time.Minute // a login ends this long after its last use
	loginHard = 8 * time.Hour    // and this long after it was issued, whatever its use
)

type loginRec struct {
	guid     string
	device   string // a peer login: the tailnet device it was minted for; "" for any other login
	bound    bool   // the node holds it for a shell session's guid; no token names it
	lastUsed time.Time
	hard     time.Time
}

// LoginGrant is a minted login and when it ends.
type LoginGrant struct {
	Token         string `json:"token,omitempty"`
	ExpiresAt     string `json:"expires_at"`
	HardExpiresAt string `json:"hard_expires_at"`
}

// LoginStatus is the answer of login.status with no flow: the caller's own login.
type LoginStatus struct {
	LoggedIn      bool   `json:"logged_in"`
	ExpiresAt     string `json:"expires_at,omitempty"`
	HardExpiresAt string `json:"hard_expires_at,omitempty"`
	// Hint names the setup step a node with a passkey and no recovery code still lacks.
	Hint string `json:"hint,omitempty"`
}

// MintLogin signs a login credential. It lives in memory only: the boot key and the usage map end with the node.
func (m *Store) MintLogin() (LoginGrant, error) { return m.mintLogin("") }

// mintLogin signs a login; a non-empty device binds it to that tailnet device.
func (m *Store) mintLogin(device string) (LoginGrant, error) {
	if m.nodeID == "" {
		return LoginGrant{}, errors.New("this node has no node id to sign a login with")
	}
	guid, err := authz.NewGUID()
	if err != nil {
		return LoginGrant{}, err
	}
	now := m.clock()
	hard := time.Unix(now.Add(loginHard).Unix(), 0)
	tok, jti, err := m.mintToken(claims{Kind: kindLogin, GUID: guid, IAT: now.Unix(), EXP: hard.Unix()})
	if err != nil {
		return LoginGrant{}, err
	}
	m.mu.Lock()
	if m.logins == nil {
		m.logins = map[string]*loginRec{}
	}
	m.logins[jti] = &loginRec{guid: guid, device: device, lastUsed: now, hard: hard}
	m.mu.Unlock()
	return LoginGrant{Token: tok, ExpiresAt: stamp(now.Add(loginIdle)), HardExpiresAt: stamp(hard)}, nil
}

// mintShellLogin records a login the node holds for a shell session's guid. Nothing is signed: the grant has no token.
func (m *Store) mintShellLogin(guid string) (LoginGrant, error) {
	var jti [8]byte
	if _, err := rand.Read(jti[:]); err != nil {
		return LoginGrant{}, err
	}
	now := m.clock()
	hard := now.Add(loginHard)
	m.mu.Lock()
	if m.logins == nil {
		m.logins = map[string]*loginRec{}
	}
	m.endSessionLoginLocked(guid) // a new tap replaces the shell's earlier login
	m.logins[hex.EncodeToString(jti[:])] = &loginRec{guid: guid, bound: true, lastUsed: now, hard: hard}
	m.mu.Unlock()
	return LoginGrant{ExpiresAt: stamp(now.Add(loginIdle)), HardExpiresAt: stamp(hard)}, nil
}

// SessionLogin gives the jti of the bound, unexpired login held for the session guid. It is not a use.
func (m *Store) SessionLogin(guid string) (jti string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLoginsLocked(m.clock())
	for id, r := range m.logins {
		if r.bound && r.guid == guid && guid != "" {
			return id, true
		}
	}
	return "", false
}

// EndSessionLogin deletes every login held for the session guid.
func (m *Store) EndSessionLogin(guid string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.endSessionLoginLocked(guid)
}

// endSessionLoginLocked deletes every login held for the session guid. The caller holds mu.
func (m *Store) endSessionLoginLocked(guid string) {
	for id, r := range m.logins {
		if r.bound && r.guid == guid {
			delete(m.logins, id)
		}
	}
}

// useLogin is true while the login is inside both limits, and counts as a use.
func (m *Store) UseLogin(jti string) bool {
	now := m.clock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLoginsLocked(now)
	r := m.logins[jti]
	if r == nil || r.device != "" {
		return false
	}
	r.lastUsed = now
	return true
}

// UsePeerLogin is true while a login bound to device is inside both limits, and counts as a use.
func (m *Store) UsePeerLogin(jti, device string) bool {
	now := m.clock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLoginsLocked(now)
	r := m.logins[jti]
	if r == nil || r.device == "" || r.device != device {
		return false
	}
	r.lastUsed = now
	return true
}

// sweepLoginsLocked deletes every login past either limit. The caller holds mu.
func (m *Store) sweepLoginsLocked(now time.Time) {
	for jti, r := range m.logins {
		if !now.Before(r.hard) || now.Sub(r.lastUsed) >= loginIdle {
			delete(m.logins, jti)
		}
	}
}

// LoginOf reports the login the caller's guid names. It is not a use.
func (m *Store) LoginOf(guid string) LoginStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLoginsLocked(m.clock())
	for _, r := range m.logins {
		if r.guid == guid && guid != "" {
			idle := r.lastUsed.Add(loginIdle)
			if idle.After(r.hard) {
				idle = r.hard
			}
			return LoginStatus{LoggedIn: true, ExpiresAt: stamp(idle), HardExpiresAt: stamp(r.hard)}
		}
	}
	return LoginStatus{}
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// completeLogin verifies the assertion in a finish body and mints the login. The grant waits on the flow for login.wait.
func (m *Store) completeLogin(f *flow, body []byte, challenge string) error {
	var a Assertion
	if err := json.Unmarshal(body, &a); err != nil {
		return err
	}
	if err := m.useAssertion(a, challenge, f.rpID, f.origin); err != nil {
		return err
	}
	if f.pair != nil {
		return nil
	}
	mint := func() (LoginGrant, error) { return m.mintLogin(f.device) }
	if f.bindGUID != "" {
		mint = func() (LoginGrant, error) { return m.mintShellLogin(f.bindGUID) }
	}
	g, err := mint()
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.grant = g
	f.mu.Unlock()
	return nil
}
