package session

import "barelyworkingcode/operator/internal/protocol"

// resolveTarget is lookupTarget, except that the alias "chief" follows the caller's topic to its lead.
func (m *Manager) resolveTarget(c protocol.Caller, name, explicit string) (*Record, Running, error) {
	if name == ChiefAlias {
		lead, err := m.chiefFor(c, explicit)
		if err != nil {
			return nil, nil, err
		}
		if lead != nil {
			rec, run, err := m.Lookup(lead.Name())
			if err != nil {
				return nil, nil, &protocol.Error{Code: protocol.CodeSessionExited, Message: "topic " + lead.Meta().LeadOf + "'s PM is unavailable, so the message was not delivered", Hint: "run: op topic show " + lead.Meta().LeadOf}
			}
			return rec, run, nil
		}
	}
	return m.lookupTarget(name)
}
