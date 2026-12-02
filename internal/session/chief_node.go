package session

import (
	"context"
	"path/filepath"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/protocol"
)

// ChiefFinder names a peer node that holds a live chief; the mesh service is the source on a node that joined a tailnet.
type ChiefFinder interface {
	ChiefPeers(ctx context.Context) ([]string, error)
}

// SetChiefFinder gives start and resume the peers to ask whether another node runs the chief.
func (m *Manager) SetChiefFinder(f ChiefFinder) {
	m.namesMu.Lock()
	m.chiefs = f
	m.namesMu.Unlock()
}

// chiefNode is the node that runs the chief when it is not this one: the node this one is pinned to, else a peer that
// reports a live chief. "" means this node is the chief node. A peer that cannot be asked does not block a start.
func (m *Manager) chiefNode(ctx context.Context) string {
	if chief, pinned, err := chiefpin.Pinned(filepath.Dir(m.root)); err == nil && pinned {
		return chief
	}
	m.namesMu.Lock()
	f := m.chiefs
	m.namesMu.Unlock()
	if f == nil {
		return ""
	}
	if names, err := f.ChiefPeers(ctx); err == nil && len(names) > 0 {
		return names[0]
	}
	return ""
}

// PinnedToChief is true when this node takes its configuration from another node's chief: a chief it holds
// is not the chief, so the forward stamps it a worker.
func (m *Manager) PinnedToChief() bool {
	_, pinned, err := chiefpin.Pinned(filepath.Dir(m.root))
	return err == nil && pinned
}

// chiefNodeRefusal is the refusal of a start or resume of the root chief on a node that is not the chief node. A
// topic's lead runs where its topic is and is not held back here. The node decides; the CLI never does.
func (m *Manager) chiefNodeRefusal(ctx context.Context) *protocol.Error {
	node := m.chiefNode(ctx)
	if node == "" {
		return nil
	}
	return &protocol.Error{
		Code:    protocol.CodeForbidden,
		Message: "this node is not the chief node",
		Hint:    "the chief runs on " + node + `: op send chief "…"`,
	}
}

// fromPinnedChief is true when the tailnet device that carried the call is the chief node this node is pinned to,
// and its op stamped the caller chief or operator (the owner at that node, or its chief). Devices are named
// op-<node>, as mesh names them. Such a call edits this node's in-memory copy of the chief's configuration.
func fromPinnedChief(stateDir string, c protocol.Caller) bool {
	if !c.Remote() || c.Device == "" || (c.Role != protocol.RoleChief && c.Role != protocol.RoleOperator) || c.Lead {
		return false
	}
	chief, pinned, err := chiefpin.Pinned(stateDir)
	return err == nil && pinned && c.Device == "op-"+chief
}
