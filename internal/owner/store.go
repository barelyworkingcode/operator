// Package owner holds the owner's identity: passkeys, the recovery code, logins, device links, the page's
// credential and the asks the owner answers. internal/authz decides who may do what and reads this through
// an interface.
package owner

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/telemetry"
)

type Options struct {
	StateDir        string
	Logger          telemetry.Logger
	Clock           func() time.Time
	ReleaseGrantTTL time.Duration
}

// Store is one node run's owner identity. The boot key signs the logins and the page credential, and lives in
// memory only.
type Store struct {
	logger          telemetry.Logger
	clock           func() time.Time
	nodeID          string
	boot            string
	key             []byte
	stateDir        string
	releaseGrantTTL time.Duration
	login           loginState
	devices         deviceLinks
	logins          map[string]*loginRec // jti -> the login minted under it; guarded by mu

	mu               sync.Mutex
	grantMu          sync.Mutex    // serializes release-grant sign, revoke, and load/check/hook/Used++/write
	asks             []*pendingAsk // oldest first, at most maxAsks
	askHook          func(Ask)
	answerHook       func(Ask, string)
	askLabel         func(session string) string // the topic label of an asking session; no decision reads it
	releaseGrantHook func(ReleaseGrantUse) error
}

// New makes a store with a new boot key. With a StateDir it reads or mints the node id; if that fails it logs
// and mints no credentials.
func New(o Options) *Store {
	ttl := ReleaseGrantTTL
	if o.ReleaseGrantTTL > 0 && o.ReleaseGrantTTL <= ReleaseGrantTTL {
		ttl = o.ReleaseGrantTTL
	}
	m := &Store{logger: o.Logger, clock: o.Clock, stateDir: o.StateDir, releaseGrantTTL: ttl}
	if m.clock == nil {
		m.clock = time.Now
	}
	var raw [40]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(fmt.Sprintf("owner: boot key: %v", err))
	}
	m.key, m.boot = raw[8:], hex.EncodeToString(raw[:8])
	if o.StateDir != "" {
		id, err := authz.NodeID(o.StateDir)
		if err != nil {
			_ = m.logger.Log(telemetry.Entry{Time: m.clock(), Level: "error", Msg: "no login or page credentials: " + err.Error(),
				Op: "authz.nodeid", Status: "error", Trace: telemetry.NewTrace(), Error: err.Error()})
		}
		m.nodeID = id
	}
	return m
}

// Boot is the 16-hex id of this node run, reported in hello.
func (m *Store) Boot() string { return m.boot }

// SetupHint names the step a node with a passkey and no recovery code still lacks, or "".
func (m *Store) SetupHint() string {
	if m.HoldsPasskey() && !m.HoldsRecovery() {
		return "run: op owner recovery --new"
	}
	return ""
}

// afterExpiry polls the store's clock every 250ms and calls onExpire once it reaches expires,
// stopping early if done closes or keepGoing returns false.
func (m *Store) afterExpiry(expires time.Time, done <-chan struct{}, keepGoing func() bool, onExpire func()) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
			if !m.clock().Before(expires) {
				onExpire()
				return
			}
			if keepGoing != nil && !keepGoing() {
				return
			}
		}
	}
}
