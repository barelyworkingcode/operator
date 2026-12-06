package authz

import (
	"fmt"

	"barelyworkingcode/operator/internal/protocol"
)

// MessageAuthority is what the node proved about a message's sender. Every field is node-produced:
// none comes from a caller's text, name or environment. The stated inputs are the role a peer states
// in its hello (ProofPeer) and, for a peer worker, the open topic its node bound it to (Topic). It never holds a credential.
type MessageAuthority struct {
	Role    string `json:"role"`
	Session string `json:"session,omitempty"`
	GUID    string `json:"guid,omitempty"`
	Origin  string `json:"origin,omitempty"`
	Proof   string `json:"proof,omitempty"`
	Topic   string `json:"-"` // a peer worker's open topic, or the topic a lead leads, as its node stamped it
	Lead    bool   `json:"-"` // a topic's chief: it reaches the workers of its own topic only
}

// ProofPeer is the Proof of a role a peer node stated for its own session.
const ProofPeer = "peer"

// ApplyPeerClaim believes the role in a peer's hello. The sending op's forward stamps it (it deletes the
// session and credential params and rewrites role and node), so it is op's provenance for the call, and
// no node rating is involved. Any other role stays a worker. Only a tag:op-chief or an untagged device is believed
// for chief, operator, lead and chief_node. A container node (onContainer) still believes chief and lead from a
// host node (tags exactly tag:op), because its host relays the chief's start and brief to it; any other tag is a worker.
func (m *Manager) ApplyPeerClaim(c protocol.Caller, h protocol.Hello, onContainer bool) protocol.Caller {
	c.ChiefNode = false
	c.Topic = ""
	if c.Carrier != protocol.CarrierTailnet {
		return c
	}
	c.Lead = false
	switch h.Role {
	case protocol.RoleChief, protocol.RoleOperator, protocol.RoleWorker:
		c.Role, c.Proof = h.Role, ProofPeer
		if h.Role == protocol.RoleOperator {
			c.Role = protocol.RoleChief
		}
		c.Human = false
	}
	c.ShellStarter = ""
	if c.WorkerNode() {
		c.Role, c.Lead, c.ChiefNode, c.Human, c.Topic = protocol.RoleWorker, false, false, false, h.Topic
		if h.Role == protocol.RoleChief || h.Role == protocol.RoleOperator || h.Role == protocol.RoleWorker {
			c.Proof = ProofPeer
		}
		return c
	}
	if c.OwnerRelay && (h.Role == protocol.RoleChief || h.Role == protocol.RoleOperator) {
		// The owner's passkey tap, relayed from a host node's terminal: a peer chief and nothing more.
		c.Role, c.Proof, c.Lead, c.ChiefNode, c.Human, c.ShellStarter, c.Topic = protocol.RoleChief, ProofPeer, false, false, false, "", ""
		return c
	}
	capped := len(c.Tags) > 0 && !c.ChiefDevice()
	if capped && (!onContainer || !c.HostNode()) && (h.Role == protocol.RoleChief || h.Role == protocol.RoleOperator) {
		c.Role, c.Proof, c.Lead, c.ChiefNode, c.Human, c.ShellStarter, c.Topic = protocol.RoleWorker, ProofPeer, false, false, false, "", ""
		return c
	}
	if h.Role == protocol.RoleChief {
		c.ShellStarter = h.Shell
	}
	c.Lead = h.Role == protocol.RoleChief && h.Lead
	c.ChiefNode = h.ChiefNode && c.Role == protocol.RoleChief && !c.Lead && !capped
	if h.Role == protocol.RoleWorker || c.Lead {
		c.Topic = h.Topic
	}
	return c
}

// AuthorityOf is the authority a caller holds. A chief is a session the node's own record rates chief; the
// operator is a caller with no session (a terminal, a login or the page); any other role is a worker.
func (m *Manager) AuthorityOf(c protocol.Caller) MessageAuthority {
	if c.Carrier == protocol.CarrierTailnet {
		// The origin is the authenticated tailnet device that carried the call, never a name in the text.
		a := MessageAuthority{Role: protocol.RoleWorker, Session: c.Session, Origin: "tailnet:" + c.Device}
		if c.Proof == ProofPeer {
			a.Role, a.Proof, a.Topic, a.Lead = c.Role, ProofPeer, c.Topic, c.Lead
		}
		return a
	}
	a := MessageAuthority{Role: c.Role, Session: c.Session, GUID: c.GUID, Origin: m.nodeID, Proof: c.Proof}
	if topic := m.leadTopic(c); topic != "" {
		a.Lead, a.Topic = true, topic
	}
	if c.Role != protocol.RoleChief && c.Role != protocol.RoleOperator {
		a.Role = protocol.RoleWorker
	}
	return a
}

// MessageDecision is the one local rule for a message to target: send and agent-directed ask
// use it, once, when the message is sent. A chief or the operator reaches anyone; anyone reaches a chief; a
// worker reaches itself, another worker through a pair bound to both identities, or a worker bound to
// the same open topic: a local one by this node's binding, a peer's by the topic its node stamped, compared with this node's binding of the target. The topic is never the message's.
func (m *Manager) MessageDecision(from MessageAuthority, target Party, targetRole string) Decision {
	switch {
	case from.Lead:
		// A topic's chief reaches the chief, the other leads and the workers of its own topic.
		if targetRole != "worker" {
			return Decision{}
		}
		if v, ok := m.sessions.(TopicView); ok && from.Topic != "" && v.TopicOf(target.GUID) == from.Topic {
			return Decision{}
		}
	case from.Role == protocol.RoleOperator || from.Role == protocol.RoleChief:
		return Decision{}
	case targetRole != "worker":
		return Decision{}
	case from.Role == protocol.RoleWorker && m.remote(from):
		// Across nodes the chief grants a pair on this node, as it does between local workers.
		if _, ok := m.FindRemotePair(target.GUID, from.Origin, from.Session); ok {
			return Decision{}
		}
		// The sender's node bound it to an open topic; this node binds the target to the same one.
		if v, ok := m.sessions.(TopicView); ok && from.Topic != "" && v.TopicOf(target.GUID) == from.Topic {
			return Decision{}
		}
	case from.Role == protocol.RoleWorker && from.GUID != "" && from.GUID == target.GUID:
		return Decision{}
	case from.Role == protocol.RoleWorker && from.GUID != "" && target.GUID != "" && m.paired(from.GUID, target.GUID):
		return Decision{}
	case from.Role == protocol.RoleWorker && from.GUID != "" && target.GUID != "":
		// Both sides are sessions of this node in one open topic, by the node's own binding.
		if id := m.sharedTopic(from.GUID, target.GUID); id != "" {
			return Decision{}
		}
	}
	return Decision{
		Outcome: Refuse, Code: protocol.CodeForbidden, Reason: "not paired",
		Message: fmt.Sprintf("This needs the operator: %s and %s are not paired.", nameOr(from.Session, "this caller"), nameOr(target.Name, "the target")),
		Hint:    `Report to chief: op send chief "…". Do not look for another way.`,
	}
}

// remote is true for a sender that came from another node.
func (m *Manager) remote(a MessageAuthority) bool {
	return a.Origin != "" && a.Origin != m.nodeID
}

func nameOr(s, alt string) string {
	if s == "" {
		return alt
	}
	return s
}

// TopicView is the optional SessionView extension for the topic rule.
type TopicView interface {
	// TopicOf is the open topic the node bound to the session guid, "" for none, for an ended or unknown
	// session. It reads the node's own record, never a request.
	TopicOf(guid string) string
	// LeadOf is the topic the named session leads, "" for any other session.
	LeadOf(session string) string
	// BoundTopic is the topic the node recorded for the named session, whether or not it still runs; "" for none.
	BoundTopic(session string) string
}

// leadTopic is the topic a lead leads: the node's own record of a local session, the topic its node stamped for a
// peer's lead. "" for any other caller.
func (m *Manager) leadTopic(c protocol.Caller) string {
	if c.Role != protocol.RoleChief {
		return ""
	}
	if c.Carrier == protocol.CarrierTailnet {
		if c.Lead {
			return c.Topic
		}
		return ""
	}
	if v, ok := m.sessions.(TopicView); ok && c.Session != "" {
		return v.LeadOf(c.Session)
	}
	return ""
}

// sharedTopic is the open topic both sessions are bound to, "" unless both answers are the same non-empty id.
func (m *Manager) sharedTopic(a, b string) string {
	v, ok := m.sessions.(TopicView)
	if !ok {
		return ""
	}
	if id := v.TopicOf(a); id != "" && id == v.TopicOf(b) {
		return id
	}
	return ""
}
