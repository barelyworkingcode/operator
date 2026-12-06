// Package authz rates every request against one verb table.
package authz

import (
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
)

// SessionView is what authz asks the session manager.
type SessionView interface {
	GUIDOf(name string) (guid, role string, terminal, held bool)
	// StarterOf is the StartedBy of the named session when it is a chief shell, else "".
	StarterOf(name string) string
}

// OwnerView is what authz asks the owner's identity store.
type OwnerView interface {
	HoldsPasskey() bool
	UseLogin(jti string) bool
	// UsePeerLogin is UseLogin for a login bound to a tailnet device: false for another device or an unbound login.
	UsePeerLogin(jti, device string) bool
	// SessionLogin gives the jti of the login the node holds for a shell session's guid. It is not a use.
	SessionLogin(guid string) (jti string, ok bool)
	// Verify checks a login or page credential: its kind (ProofLogin or ProofPage), the guid a login holds and its jti.
	Verify(cred string) (kind, guid, jti string, ok bool)
	Boot() string
}

type Options struct {
	StateDir string
	Logger   telemetry.Logger
	Sessions SessionView
	Owner    OwnerView
	Clock    func() time.Time
}

// Proof is what a caller holds beyond its carrier: a login (its jti) or the page. Shell marks the login the node
// holds for a shell session.
type Proof struct {
	Kind, JTI string
	Shell     bool
}

type Manager struct {
	logger   telemetry.Logger
	clock    func() time.Time
	nodeID   string
	owner    OwnerView
	sessions SessionView
	stateDir string

	mu     sync.Mutex
	pairMu sync.Mutex // guards pairs.json

	refusals []Entry // oldest first, at most refusalRing
}

// New makes a manager. With a StateDir it reads or mints the node id; if that fails it logs.
func New(o Options) *Manager {
	m := &Manager{logger: o.Logger, clock: o.Clock, sessions: o.Sessions, stateDir: o.StateDir, owner: o.Owner}
	if m.clock == nil {
		m.clock = time.Now
	}
	if o.StateDir != "" {
		id, err := NodeID(o.StateDir)
		if err != nil {
			m.logEntry("error", "authz.nodeid", "error", "no node id: "+err.Error(), "", "", err.Error())
		}
		m.nodeID = id
	}
	return m
}

func (m *Manager) logEntry(level, op, status, msg, session, trace, errText string) {
	if trace == "" {
		trace = telemetry.NewTrace()
	}
	_ = m.logger.Log(telemetry.Entry{Time: m.clock(), Level: level, Msg: msg, Op: op, Status: status, Trace: trace, Session: session, Error: errText})
}

// SetSessions sets the session view. Call it once, before the node serves.
func (m *Manager) SetSessions(s SessionView) { m.sessions = s }

// Boot is the 16-hex id of this node run, reported in hello.
func (m *Manager) Boot() string { return m.owner.Boot() }

// loginNeeded is the refusal for a caller that holds no login. A node with no passkey has nothing to
// log in with, so its hint names the enrolment.
func (m *Manager) loginNeeded() Decision {
	hint := "Ask them to run op owner login. Do not look for another way."
	if !m.passkeyHere() {
		hint = "Ask them to run op owner login --enroll. Do not look for another way."
	}
	return Decision{Outcome: LoginNeeded, Code: protocol.CodeLoginNeeded, Message: "This needs the operator.", Hint: hint}
}

// Authorize rates a request. Every node enforces: a worker is refused everything outside its few verbs, and a
// caller with no login is refused the few verbs that need one (an approve yes and the passkey verbs).
func (m *Manager) Authorize(c protocol.Caller, p Proof, method string, t Target) Decision {
	// A login is checked on every request, and each request is a use for the idle limit.
	// A lapsed login gives no proof; the caller stays the terminal caller.
	if p.Kind == ProofLogin && !m.owner.UseLogin(p.JTI) {
		p = Proof{}
	}
	// A shell's login never enrols a passkey, makes a recovery code, begins another ceremony or answers an ask:
	// those keep the owner's own tap, ask or console.
	if p.Shell && (method == "passkey.add" || method == "passkey.recovery" || method == "approve" || (method == "login.begin" && t.Kind != "login")) {
		p = Proof{}
	}
	if d, refused := m.roleGate(c, method, t); refused {
		return d
	}
	if chief, ok := m.pinnedTo(); ok && (method == "login.begin" || method == "passkey.add" || method == "passkey.recovery") {
		return Decision{Outcome: Refuse, Code: protocol.CodeForbidden, Reason: "pinned node",
			Message: "the owner's passkey is on the chief node " + chief, Hint: "run it on " + chief + ": op " + verbOf(method)}
	}
	if method == "login.begin" && t.Kind == "release_grant" && (c.Session != "" || c.Remote()) {
		// A session only raises the ask; the owner's passkey tap in the page signs. Lead and worker never reach here.
		if c.Role == protocol.RoleChief && c.Session != "" && !c.Remote() && m.passkeyHere() {
			return Decision{Outcome: AskOwner, Reason: "release grant"}
		}
		return Decision{Outcome: Refuse, Code: protocol.CodeForbidden, Reason: "release_grant requires local owner",
			Message: "This needs the owner at this node's console.", Hint: "Only the owner can sign a release grant."}
	}
	// A yes to an ask is the owner's: a login or the page. A session, the chief included, may not say yes to its own
	// request; a no may come from anyone who reaches the verb.
	if method == "approve" && t.Kind != "no" && !ownerProof(p) {
		if c.Session != "" {
			return Decision{Outcome: Refuse, Code: protocol.CodeForbidden, Reason: "approve by a session", Message: "This needs the owner: a session may not answer an ask.", Hint: "Only the owner answers an ask. Wait for the answer."}
		}
		d := m.loginNeeded()
		d.Hint = "Only the owner answers an ask. Wait for the answer."
		d.Reason = "approve needs a login"
		return d
	}
	if sensitive(method, t) {
		return m.decideSensitive(c, p, method, t)
	}
	return Decision{}
}

// roleGate is the role table applied to one request: a worker and a lead may call only the rows that name them,
// a lead only inside its own topic, and a message to a worker follows the topic and pair rule. The chief and the
// owner pass.
func (m *Manager) roleGate(c protocol.Caller, method string, t Target) (Decision, bool) {
	kind := ""
	switch {
	case c.Role == protocol.RoleWorker:
		kind = kindWorker
	case c.Role == protocol.RoleChief && m.leadTopic(c) != "":
		kind = kindLead
	default:
		return Decision{}, false
	}
	rule := ruleOf(method)
	if kind == kindWorker && c.Session == "" && (c.WorkerNode() && rule.allows(kindWorkerNode) || c.HostNode() && rule.allows(kindHostNode)) {
		return Decision{}, false
	}
	if !rule.allows(kind) {
		return refuse(c, kind, method, t), true
	}
	// A host node's own terminal caller may raise and wait on its peer login; the handler binds both to its device.
	peerLogin := c.HostNode() && c.Session == "" && (method == "login.wait" || method == "login.begin" && t.Kind == "peer")
	if (method == "login.begin" || method == "login.wait" || method == "login.status") && !peerLogin && (c.Remote() || (method == "login.begin" && t.Kind != "login")) {
		return refuse(c, kind, method, t), true
	}
	if kind == kindLead && rule.Scope == "own-topic" && !m.inOwnTopic(c, method, t) {
		return refuse(c, kind, method, t), true
	}
	if method == "send" || method == "ask" {
		return m.pairGate(c, t.pairTarget(method))
	}
	return Decision{}, false
}

// refuse is the refusal of a worker or a lead that calls a method outside its row.
func refuse(c protocol.Caller, kind, method string, t Target) Decision {
	verb := verbOf(method)
	if method == "owner.allow" {
		verb = strings.TrimPrefix(t.Command, "op ") // the CLI verb that asked, not the method
	}
	msg, hint := Refusal(c.Session, kind, verb)
	return Decision{Outcome: Refuse, Code: protocol.CodeForbidden, Reason: kind, Message: msg, Hint: hint}
}

// inOwnTopic is true when the session or the topic the request names is the lead's own. A request that names
// neither (a start, which the handler checks) is the lead's.
func (m *Manager) inOwnTopic(c protocol.Caller, method string, t Target) bool {
	mine := m.leadTopic(c)
	if strings.HasPrefix(method, "topic.") {
		return t.ID == "" || t.ID == mine
	}
	if t.Name == "" {
		return true
	}
	if _, _, _, held := m.sessionOf(t.Name); !held {
		return true // a name the node does not hold is the handler's not_found
	}
	v, ok := m.sessions.(TopicView)
	return ok && v.BoundTopic(t.Name) == mine
}

// The Proof.Kind of a valid login credential and of the page's own credential.
const (
	ProofLogin = "login"
	ProofPage  = "page"
)

// NodeID is this node's id, or "" when it has none.
func (m *Manager) NodeID() string { return m.nodeID }

// cliVerb names the verb a person types for a method whose name is not that verb with dots as spaces.
var cliVerb = map[string]string{
	"login.begin": "owner login", "login.wait": "owner login", "login.status": "owner status",
	"passkey.add": "owner passkey", "passkey.recovery": "owner recovery", "approve": "owner approve",
	"refusals": "node refusals", "grant.put": "project grant add", "grant.rm": "project grant rm", "grant.ls": "project grant ls", "pair": "pair add", "unpair": "pair rm", "pairs": "pair ls",
}

func verbOf(method string) string {
	if v, ok := cliVerb[method]; ok {
		return v
	}
	return strings.ReplaceAll(method, ".", " ")
}
