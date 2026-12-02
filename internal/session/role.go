package session

import (
	"barelyworkingcode/operator/internal/protocol"
)

const (
	SessionRoleChief  = "chief"
	SessionRoleLead   = "lead"
	SessionRoleWorker = "worker"

	// legacyRoleOperator is the name meta.json and old callers gave the chief role.
	legacyRoleOperator = "operator"
)

// NormalizeRole turns the old spelling of the chief role into the current one.
func NormalizeRole(role string) string {
	if role == legacyRoleOperator {
		return SessionRoleChief
	}
	return role
}

func roleOrWorker(role string) string {
	if role == SessionRoleChief {
		return SessionRoleChief
	}
	return SessionRoleWorker
}

// displayRole is the role ps shows: a topic's chief is a lead.
func displayRole(meta Meta) string {
	if r := roleOrWorker(meta.Role); r == SessionRoleChief && meta.LeadOf != "" {
		return SessionRoleLead
	}
	return roleOrWorker(meta.Role)
}

// isRootChief is true for the node's own root chief, and false for a topic PM (LeadOf != "").
func isRootChief(meta Meta) bool {
	return meta.Role == SessionRoleChief && meta.LeadOf == ""
}

// isChiefShell is a terminal session a verified chief started: it acts as the chief.
func isChiefShell(rec *Record) bool {
	return isTerminalSession(rec) && rec.Meta().StartedBy != ""
}

// callerRole is the serve.RoleFunc of this node. It reads the role from the node's own meta.json,
// never from the caller.
func (m *Manager) callerRole(name string) (string, bool) {
	rec, _, err := m.Lookup(name)
	if err != nil {
		return protocol.RoleWorker, false
	}
	if rec.Meta().Role == SessionRoleChief || isChiefShell(rec) {
		return protocol.RoleChief, true
	}
	return protocol.RoleWorker, true
}

// StarterOf is authz.SessionView: the StartedBy of the named session when it is a chief shell, else "".
func (m *Manager) StarterOf(name string) string {
	rec, _, err := m.Lookup(name)
	if err != nil || !isChiefShell(rec) {
		return ""
	}
	return rec.Meta().StartedBy
}

// chiefStarter is "<node>/<session>" when c is a verified chief that may start a chief shell, else "".
// A chief shell passes on its own starter, so the shell it starts names the original chief. A lead and a peer lead start none.
func (m *Manager) chiefStarter(c protocol.Caller) string {
	if c.Role != protocol.RoleChief {
		return ""
	}
	switch {
	case c.Remote():
		return "" // a peer chief's shell is a worker here: only the chief node runs the chief
	case c.Session != "":
		if c.ShellStarter != "" {
			return c.ShellStarter
		}
		rec, _, err := m.Lookup(c.Session)
		if err != nil || rec.Meta().Role != SessionRoleChief || rec.Meta().LeadOf != "" {
			return ""
		}
		return m.nodeName() + "/" + c.Session
	}
	return ""
}

// GUIDOf is authz.SessionView: the guid, role ("chief" or "worker"), terminal-ness of the named
// session, and whether this node holds it. An unknown name gives held false.
func (m *Manager) GUIDOf(name string) (guid, role string, terminal, held bool) {
	rec, _, err := m.Lookup(name)
	if err != nil {
		return "", SessionRoleWorker, false, false
	}
	meta := rec.Meta()
	return meta.GUID, roleOrWorker(meta.Role), isTerminalSession(rec), true
}
