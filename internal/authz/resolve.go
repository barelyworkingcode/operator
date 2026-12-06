package authz

import (
	"barelyworkingcode/operator/internal/protocol"
)

// Resolve adds what a hello's credential proves to the caller the carrier gave. A session the node holds is
// rated by its own record (the caller's role came from it), a login or page credential gives its proof, and a
// credential that does not verify is dropped without a word to the caller.
func (m *Manager) Resolve(base protocol.Caller, hello protocol.Hello) (protocol.Caller, Proof) {
	c, p := m.verifyHello(base, hello)
	if c.Carrier == protocol.CarrierTailnet {
		return c, p
	}
	if c.Session != "" && c.Node != protocol.NodeUnknown {
		if guid, _, terminal, held := m.sessionOf(c.Session); held {
			c.GUID = guid
			// A terminal-adapter shell holds the login the owner tapped for it; an agent session never does.
			if terminal && p.Kind == "" {
				if jti, ok := m.owner.SessionLogin(guid); ok {
					p = Proof{Kind: ProofLogin, JTI: jti, Shell: true}
					c.Proof = ProofLogin
				}
			}
		}
		if c.Role == protocol.RoleChief {
			c.ShellStarter = m.starterOf(c.Session)
			c.Lead = m.leadTopic(c) != ""
		}
	}
	// A caller with no session is the terminal caller: whoever holds the node's console is the owner. A login or
	// the page credential is the proof the few sensitive verbs ask for (Proof), not what makes the caller human.
	c.Human = c.Role == protocol.RoleOperator
	if c.Channel == protocol.ChannelPage && p.Kind != ProofPage {
		c.Channel = ""
	}
	return c, p
}

func (m *Manager) verifyHello(base protocol.Caller, hello protocol.Hello) (protocol.Caller, Proof) {
	if hello.Credential == "" {
		m.notePageWithoutCredential(base)
		return base, Proof{}
	}
	if base.Carrier == protocol.CarrierTailnet {
		return m.verifyPeerLogin(base, hello.Credential), Proof{}
	}
	kind, guid, jti, ok := m.owner.Verify(hello.Credential)
	if !ok {
		m.notePageWithoutCredential(base)
		return base, Proof{}
	}
	if kind == ProofPage {
		// Only the page channel can use it; a session keeps its own rating and gets no proof.
		if base.Channel != protocol.ChannelPage {
			return base, Proof{}
		}
		base.Proof = ProofPage
		return base, Proof{Kind: ProofPage}
	}
	// A login credential does not make a caller the page.
	m.notePageWithoutCredential(base)
	// A login held by a session's own process gets that session's rating and no proof.
	if g, _, _, _ := m.sessionOf(base.Session); g != "" {
		m.note("login_from_session", "a login credential came from a session's process; it is ignored", base.Session)
		return base, Proof{}
	}
	if !m.owner.UseLogin(jti) {
		return base, Proof{}
	}
	base.GUID, base.Proof = guid, ProofLogin
	return base, Proof{Kind: ProofLogin, JTI: jti}
}

// verifyPeerLogin marks a host node's no-session hello that carries a login this node minted for that device. A peer
// login gives no proof; any other credential on a tailnet hello is ignored.
func (m *Manager) verifyPeerLogin(base protocol.Caller, cred string) protocol.Caller {
	if kind, _, jti, ok := m.owner.Verify(cred); ok && kind == ProofLogin && base.HostNode() && base.Session == "" && m.owner.UsePeerLogin(jti, base.Device) {
		base.OwnerRelay = true
		return base
	}
	m.note("credential_from_peer", "a tailnet hello holds a credential; it is ignored", base.Session)
	return base
}

// notePageWithoutCredential logs that a hello claimed the page channel without a valid page
// credential. Resolve then drops the channel.
func (m *Manager) notePageWithoutCredential(c protocol.Caller) {
	if c.Channel != protocol.ChannelPage {
		return
	}
	m.logEntry("warn", "authz.decision", "denied", "method hello, caller "+c.Role+", reason page channel without a page credential: the page channel needs the node's page credential", "", "", "")
}

func (m *Manager) sessionOf(name string) (guid, role string, terminal, held bool) {
	if name == "" || m.sessions == nil {
		return
	}
	return m.sessions.GUIDOf(name)
}

func (m *Manager) note(reason, msg, session string) {
	m.logEntry("warn", "authz.resolve", reason, reason+": "+msg, session, "", "")
}

func (m *Manager) starterOf(name string) string {
	if name == "" || m.sessions == nil {
		return ""
	}
	return m.sessions.StarterOf(name)
}
