package authz

import (
	"slices"

	"barelyworkingcode/operator/internal/protocol"
)

// The role table: one row per method, and the only place that says who may call it. Three kinds of caller reach
// it. The chief, and the owner at a terminal or on the page, may call every method (a few ask for the owner's
// Allow first: sensitive.go). A lead, a topic's chief, may call the rows that name it. A worker may call the rows
// that name it. A method with no row is the chief's alone.
//
// Rule.Scope narrows a lead's row: "own-topic" means the session or topic it names must be the lead's own.

const (
	kindWorker = "worker"
	kindLead   = "lead"
	// kindWorkerNode is a tag:op-worker node's own call: no session in the hello.
	kindWorkerNode = "worker-node"
	// kindHostNode is a pinned host node's own call (tags exactly tag:op): no session in the hello.
	kindHostNode = "host-node"
)

// Rule is who may call one method besides the chief and the owner.
type Rule struct {
	Roles []string // kindWorker and/or kindLead
	Scope string   // "", or "own-topic" for a lead
}

func (r Rule) allows(kind string) bool {
	return slices.Contains(r.Roles, kind)
}

var (
	// anyCaller: a worker, a lead, the chief. The plumbing a session's own op needs, and the messages it sends.
	anyCaller = Rule{Roles: []string{kindWorker, kindLead}}
	// leadRead: a read; a lead may call it, a worker may not.
	leadRead = Rule{Roles: []string{kindLead}}
	// leadOwn: a write on the lead's own topic or its workers.
	leadOwn = Rule{Roles: []string{kindLead}, Scope: "own-topic"}
	// leadStart: a lead starts only into its own topic and never a chief; the start handler checks both.
	leadStart = Rule{Roles: []string{kindLead}}
	// chiefOnly: the chief and the owner.
	chiefOnly = Rule{}
	// nodeOnly: a worker or host node's own plumbing call (credential slots, shared ports).
	nodeOnly = Rule{Roles: []string{kindWorkerNode, kindHostNode}}
	// hostNodeOnly: a pinned host node's own pull of its config.
	hostNodeOnly = Rule{Roles: []string{kindHostNode}}
	// leadOrNode: a lead's own-topic write, or a worker or host node's own call; the scope binds a lead only.
	// leadOrHost: a lead's own-topic write, or a pinned host node's own call; the handler binds a host node to the topics it coordinates.
	leadOrHost = Rule{Roles: []string{kindLead, kindHostNode}, Scope: "own-topic"}
	leadOrNode = Rule{Roles: []string{kindLead, kindWorkerNode, kindHostNode}, Scope: "own-topic"}
)

// roles has one row for every method a handler may register.
var roles = map[string]Rule{
	// Plumbing and messages: a session's own op. send and ask add the target rule (MessageDecision).
	"hello": anyCaller, "ping": anyCaller, "ps": anyCaller, "note": anyCaller, "forward": anyCaller, "mesh.chiefs": anyCaller,
	"mesh.find": anyCaller, "rename": anyCaller, "waiting.set": anyCaller, "outbox.put": anyCaller,
	"topic.members": anyCaller, "mcp.via.tools": anyCaller, "mcp.via.call": anyCaller,
	"ask": anyCaller, "send": anyCaller,
	"login.begin": anyCaller, "login.wait": anyCaller, "login.status": anyCaller,

	// A container worker's own jobs. The service handlers admit only the services its project is granted.
	"service.list": anyCaller, "service.result": anyCaller, "service.submit": {Roles: []string{kindWorker}}, "service.cancel": {Roles: []string{kindWorker}},

	// Reads.
	"peek": leadRead, "transcript": leadRead, "image": leadRead, "asset": leadRead, "assets": leadRead, "watch": leadRead,
	"wait": leadRead, "wait.async": leadRead, "events": leadRead, "changes": leadRead, "logs": leadRead, "stats": leadRead, "trace": leadRead, "questions": leadRead,
	"node.stats": leadRead, "node.jobs": leadRead, "node.upgrade_status": leadRead, "tools": leadRead, "mesh.peers": leadRead, "notify.log": leadRead,
	"project.ls": leadRead, "project.plan": leadRead, "mockup.list": leadRead, "refusals": leadRead, "asks": leadRead,
	"topic.show": leadRead, "topic.ls": leadRead, "topic.audit": leadRead,
	"agent.ls": leadRead, "agent.show": leadRead, "mcp.ls": leadRead, "mcp.endpoint": leadRead, "mcp.state": leadRead,
	"grant.ls": leadRead, "pairs": leadRead, "usage": leadRead,

	// A lead's own topic.
	"start": leadStart, "resume": leadOwn, "stop": leadOwn, "kill": leadOwn, "cancel": leadOwn, "answer": leadOwn,
	"topic.new": leadStart, "topic.done": leadOwn, "topic.log": leadOwn, "topic.summary": leadOwn, "topic.record": leadOrNode, "topic.join": leadOwn,
	// A lead's node tells the peer that holds its worker to bind, stop, reap and audit it: the topic coordinator's calls.
	"topic.bind": leadOwn, "topic.stop": leadOrHost, "topic.reap": leadOrHost, "topic.audit.record": leadOrNode,
	"worker.retire": leadOwn,

	// The chief and the owner: everything else.
	"echo": chiefOnly, "probe": chiefOnly, "attach": chiefOnly, "terminal": chiefOnly, "slash": chiefOnly, "clear": chiefOnly,
	"shell": chiefOnly, "project.start": chiefOnly, "project.put": chiefOnly, "project.rm": chiefOnly,
	"mesh.join": chiefOnly, "mesh.leave": chiefOnly, "mesh.check": chiefOnly, "notify.start": chiefOnly, "notify.test": chiefOnly,
	"notify.send": chiefOnly, "page.start": chiefOnly, "page.focus": chiefOnly, "page.link": chiefOnly, "page.apps": chiefOnly, "page.apps.rm": chiefOnly, "mockup.open": chiefOnly, "page.open": chiefOnly, "file.read": chiefOnly, "file.write": chiefOnly,
	"topic.reopen": chiefOnly, "topic.release": chiefOnly, "topic.rename": chiefOnly,
	"mcp.hold": chiefOnly, "mcp.put": chiefOnly, "mcp.rm": chiefOnly, "mcp.run": chiefOnly, "mcp.call": chiefOnly,
	// A pinned node relays its project sessions' MCP lists and calls to the chief, which checks and records them.
	"mcp.relay.tools": hostNodeOnly, "mcp.relay.call": hostNodeOnly,
	"service.put": chiefOnly,
	"config.pull": hostNodeOnly, "config.facts": chiefOnly, "config.sync": chiefOnly, "config.nudge": chiefOnly, "config.get": chiefOnly, "secret.get": chiefOnly, "credential.get": nodeOnly, "credential.put": nodeOnly, "usage.observe": nodeOnly,
	"tool.config.put": chiefOnly, "tool.config.rm": chiefOnly, "tool.config.default": chiefOnly,
	"grant.put": chiefOnly, "grant.rm": chiefOnly, "credential.rotate": chiefOnly, "owner.allow": chiefOnly,
	"node.restart": chiefOnly, "node.down": chiefOnly, "node.set": chiefOnly,
	// The node that made a worker clones, reads and archives its /work over the host door; the handlers admit nothing else.
	"worker.clone": chiefOnly, "worker.status": chiefOnly, "worker.archive": chiefOnly,
	"node.sweep": chiefOnly, "container.run": leadOwn, "node.jobs.run": chiefOnly, "pair": chiefOnly, "unpair": chiefOnly, "pairs.prune": chiefOnly,
	"passkey.add": chiefOnly, "passkey.recovery": chiefOnly, "approve": chiefOnly,
	"goal.add": chiefOnly, "goal.ls": chiefOnly, "goal.done": chiefOnly, "goal.rm": chiefOnly, "schedule.add": chiefOnly, "schedule.ls": chiefOnly, "schedule.rm": chiefOnly, "schedule.run": chiefOnly, "snapshot": chiefOnly,
	"port.add": chiefOnly, "port.ls": chiefOnly, "port.rm": chiefOnly, "port.dial": nodeOnly,
	"share.add": chiefOnly, "share.ls": nodeOnly, "share.enable": chiefOnly, "share.disable": chiefOnly, "share.rm": chiefOnly,
}

// Known reports whether a method has a row. serve refuses to register a method without one.
func Known(method string) bool { _, ok := roles[method]; return ok }

// Allows reports whether caller c may call method under the role table.
// An empty method resolves to chiefOnly (operator and root chief only).
func Allows(c protocol.Caller, method string) bool {
	switch {
	case c.Role == protocol.RoleOperator:
		return true
	case c.Role == protocol.RoleChief && !c.Lead:
		return true
	case c.Role == protocol.RoleChief && c.Lead:
		return ruleOf(method).allows(kindLead)
	default:
		return ruleOf(method).allows(kindWorker)
	}
}

// ruleOf is the row of a method; a method with no row is the chief's alone, so an unrated name is never open to a
// worker or a lead.
func ruleOf(method string) Rule { return roles[method] }
