package authz

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/protocol"
)

const pairsFile = "pairs.json"

// Party is one side of a pair. The guid is the identity; the name is what the owner typed.
type Party struct {
	Node string `json:"node"`
	GUID string `json:"guid"`
	Name string `json:"name"`
}

// Pair lets two workers send to each other. A party on another node has no guid: it is the session
// name on the node whose origin (PeerOrigin) the party holds.
type Pair struct {
	ID            string `json:"id"`
	A             Party  `json:"a"`
	B             Party  `json:"b"`
	EstablishedAt string `json:"established_at"`
	GrantedBy     string `json:"granted_by"`
}

// PeerOrigin is the origin of a message that came over the tailnet from device.
func PeerOrigin(device string) string { return "tailnet:" + device }

// Keeper is the optional SessionView extension that says whether a session still exists in a form
// that can be resumed: killed and unresumable sessions are not kept. Without it, a session is kept.
type Keeper interface{ Keeps(guid string) bool }

func (m *Manager) keeps(guid string) bool {
	if k, ok := m.sessions.(Keeper); ok {
		return k.Keeps(guid)
	}
	return m.sessions != nil
}

func (m *Manager) readPairs() ([]Pair, error) {
	b, err := os.ReadFile(filepath.Join(m.stateDir, "authz", pairsFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read pairs: %w", err)
	}
	var doc struct {
		Pairs []Pair `json:"pairs"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("read pairs: %w", err)
	}
	return doc.Pairs, nil
}

func (m *Manager) writePairs(ps []Pair) error {
	return atomicfile.WriteJSONIndent(filepath.Join(m.stateDir, "authz", pairsFile), struct {
		Pairs []Pair `json:"pairs"`
	}{ps}, 0o600)
}

func (p Pair) joins(a, b string) bool {
	return (p.A.GUID == a && p.B.GUID == b) || (p.A.GUID == b && p.B.GUID == a)
}

// Pairs lists the stored pairs, oldest first.
func (m *Manager) Pairs() ([]Pair, error) {
	m.pairMu.Lock()
	defer m.pairMu.Unlock()
	ps, err := m.readPairs()
	if ps == nil {
		ps = []Pair{}
	}
	return ps, err
}

// AddPair records a pair of two sessions. created is false when the pair already exists.
func (m *Manager) AddPair(a, b Party) (p Pair, created bool, err error) {
	m.pairMu.Lock()
	defer m.pairMu.Unlock()
	ps, err := m.readPairs()
	if err != nil {
		return Pair{}, false, err
	}
	for _, old := range ps {
		if old.joins(a.GUID, b.GUID) {
			return old, false, nil
		}
	}
	id, err := randHex(8, "make a pair id")
	if err != nil {
		return Pair{}, false, err
	}
	a.Node, b.Node = m.nodeID, m.nodeID
	p = Pair{ID: id, A: a, B: b, EstablishedAt: m.clock().UTC().Format(time.RFC3339), GrantedBy: m.nodeID}
	return p, true, m.writePairs(append(ps, p))
}

// RemovePair drops the pair of two sessions and reports whether there was one.
func (m *Manager) RemovePair(a, b string) (bool, error) {
	m.pairMu.Lock()
	defer m.pairMu.Unlock()
	ps, err := m.readPairs()
	if err != nil {
		return false, err
	}
	before := len(ps)
	ps = slices.DeleteFunc(ps, func(p Pair) bool { return p.joins(a, b) })
	if len(ps) == before {
		return false, nil
	}
	return true, m.writePairs(ps)
}

// PrunePairs drops every pair that has a session that is gone or cannot be resumed, and returns them.
func (m *Manager) PrunePairs() ([]Pair, error) {
	m.pairMu.Lock()
	defer m.pairMu.Unlock()
	ps, err := m.readPairs()
	if err != nil {
		return nil, err
	}
	kept, dead := ps[:0:0], []Pair{}
	for _, p := range ps {
		if m.partyKept(p.A) && m.partyKept(p.B) {
			kept = append(kept, p)
		} else {
			dead = append(dead, p)
		}
	}
	if len(dead) == 0 {
		return dead, nil
	}
	return dead, m.writePairs(kept)
}

// partyKept checks only this node's own parties: a remote party is not a local session.
func (m *Manager) partyKept(p Party) bool {
	return p.Node != m.nodeID || m.keeps(p.GUID)
}

func (m *Manager) paired(a, b string) bool {
	m.pairMu.Lock()
	defer m.pairMu.Unlock()
	ps, _ := m.readPairs() // an unreadable store pairs nobody
	for _, p := range ps {
		if p.joins(a, b) {
			return m.keeps(a) && m.keeps(b)
		}
	}
	return false
}

// pairGate refuses a worker's message to another worker unless the owner paired them or they share an
// open topic. A target that is not a worker, or that this node does not hold, is left to the handler.
func (m *Manager) pairGate(c protocol.Caller, target string) (Decision, bool) {
	if target == "" || m.sessions == nil {
		return Decision{}, false
	}
	guid, role, _, held := m.sessions.GUIDOf(target)
	if !held {
		return Decision{}, false
	}
	from, to := m.AuthorityOf(c), Party{Node: m.nodeID, GUID: guid, Name: target}
	d := m.MessageDecision(from, to, role)
	return d, d.Outcome != Allow
}

func findRemotePairIndex(ps []Pair, guid, origin, name string) int {
	return slices.IndexFunc(ps, func(p Pair) bool {
		return (p.A.GUID == guid && p.B.Node == origin && p.B.Name == name) ||
			(p.B.GUID == guid && p.A.Node == origin && p.A.Name == name)
	})
}

// AddRemotePair records that the session name on the node with origin may send to the local session.
func (m *Manager) AddRemotePair(local Party, origin, name string) (p Pair, created bool, err error) {
	m.pairMu.Lock()
	defer m.pairMu.Unlock()
	ps, err := m.readPairs()
	if err != nil {
		return Pair{}, false, err
	}
	if i := findRemotePairIndex(ps, local.GUID, origin, name); i >= 0 {
		return ps[i], false, nil
	}
	id, err := randHex(8, "make a pair id")
	if err != nil {
		return Pair{}, false, err
	}
	local.Node = m.nodeID
	p = Pair{ID: id, A: local, B: Party{Node: origin, Name: name}, EstablishedAt: m.clock().UTC().Format(time.RFC3339), GrantedBy: m.nodeID}
	return p, true, m.writePairs(append(ps, p))
}

// RemoveRemotePair drops that record and reports whether there was one.
func (m *Manager) RemoveRemotePair(guid, origin, name string) (bool, error) {
	m.pairMu.Lock()
	defer m.pairMu.Unlock()
	ps, err := m.readPairs()
	if err != nil {
		return false, err
	}
	i := findRemotePairIndex(ps, guid, origin, name)
	if i < 0 {
		return false, nil
	}
	return true, m.writePairs(slices.Delete(ps, i, i+1))
}

// FindRemotePair is the record that lets the session name on the node with origin send to the local session guid.
func (m *Manager) FindRemotePair(guid, origin, name string) (Pair, bool) {
	m.pairMu.Lock()
	defer m.pairMu.Unlock()
	ps, _ := m.readPairs()
	if i := findRemotePairIndex(ps, guid, origin, name); i >= 0 {
		return ps[i], true
	}
	return Pair{}, false
}
