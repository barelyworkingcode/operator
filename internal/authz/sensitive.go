package authz

import (
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/protocol"
)

// sensitive is true for the few requests that need the owner's own word: a login or the page, or the owner's
// Allow on a pending ask. This one table is the list; Authorize reads nothing else.
func sensitive(method string, t Target) bool {
	switch method {
	case "mcp.put", "mesh.leave", "passkey.add", "passkey.recovery", "owner.allow":
		return true
	case "page.link":
		return t.New
	case "login.begin":
		return t.Kind == "enroll"
	}
	return false
}

// ownerProof is true for a caller that holds the owner's login or the page credential.
func ownerProof(p Proof) bool { return p.Kind == ProofLogin || p.Kind == ProofPage }

// terminalOwnerVerbs are the owner.allow commands a local terminal caller runs without a passkey login.
var terminalOwnerVerbs = map[string]bool{
	"op node down":           true,
	"op node restart --live": true,
	"op node repair --live":  true,
}

// decideSensitive rates a sensitive request from a caller that is not a worker. The owner's proof allows it. A
// chief (a lead and a chief shell included) is held for the owner's Allow, and has no way to be asked without
// a passkey to answer with. A terminal caller without a login needs one, except for terminalOwnerVerbs or on a
// node with no passkey, where it is the bootstrap.
func (m *Manager) decideSensitive(c protocol.Caller, p Proof, method string, t Target) Decision {
	switch {
	case ownerProof(p):
		return Decision{}
	case c.Remote() && c.Role == protocol.RoleChief:
		// Asks are held only on the chief node, where the owner can answer. A peer's chief or lead does not wait here.
		return Decision{Outcome: Refuse, Code: protocol.CodeForbidden, Reason: "peer chief",
			Message: "This needs the owner.", Hint: "sensitive verbs ask the owner on the chief node: run it there"}
	case c.Role == protocol.RoleChief:
		if m.passkeyHere() {
			return Decision{Outcome: AskOwner, Reason: "owner allow"}
		}
		return Decision{Outcome: LoginNeeded, Code: protocol.CodeLoginNeeded, Reason: "no passkey to answer with",
			Message: "This needs the owner.", Hint: "no passkey to answer with: the owner runs op owner passkey at this node's console"}
	case method == "owner.allow" && terminalOwnerVerbs[t.Command] && !c.Remote():
		return Decision{}
	case m.passkeyHere():
		d := m.loginNeeded()
		d.Reason = "needs a login"
		return d
	}
	return Decision{}
}

// pinnedTo names the chief node this node takes its configuration from. Such a node runs no passkey ceremony:
// the owner's passkeys and logins are the chief's.
func (m *Manager) pinnedTo() (string, bool) {
	chief, pinned, err := chiefpin.Pinned(m.stateDir)
	return chief, err == nil && pinned
}

// passkeyHere is true when this node asks its own passkeys. A pinned node holds none, whatever its passkeys.json
// says, so its console is the owner as on a node with no passkey.
func (m *Manager) passkeyHere() bool {
	if _, pinned := m.pinnedTo(); pinned {
		return false
	}
	return m.owner.HoldsPasskey()
}
