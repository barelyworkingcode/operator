package session

import (
	"slices"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/protocol"
)

// launchSecrets uses inline tailnet secrets for this session without changing the held set.
// Tailnet callers that send none use the held set; direct callers replace it when they send any.
func (m *Manager) launchSecrets(c protocol.Caller, given []Secret) []Secret {
	if c.Remote() && len(given) > 0 {
		return given
	}
	m.holdMu.Lock()
	defer m.holdMu.Unlock()
	if c.Remote() {
		return append([]Secret(nil), m.held...)
	}
	if len(given) > 0 {
		m.held = append([]Secret(nil), given...)
	}
	return given
}

// heldNames is the names of the secrets this node holds, never the values: the held set, and the secrets of the
// chief's copy on a node that pulls its configuration.
func (m *Manager) heldNames() []string {
	m.holdMu.Lock()
	names := secretNames(m.held)
	m.holdMu.Unlock()
	for _, s := range chiefpin.Held().Secrets {
		if !slices.Contains(names, s.Name) {
			names = append(names, s.Name)
		}
	}
	return names
}

func secretNames(secrets []Secret) []string {
	names := make([]string, 0, len(secrets))
	for _, s := range secrets {
		names = append(names, s.Name)
	}
	return names
}
