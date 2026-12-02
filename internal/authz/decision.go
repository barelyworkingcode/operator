package authz

import (
	"fmt"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
)

type Outcome int

const (
	Allow Outcome = iota
	Refuse
	LoginNeeded
	// AskOwner: the caller may run the method once the owner says yes.
	AskOwner
)

// Target is what a request names, read from its params for the rows that need it.
type Target struct {
	Name, Role, Kind, To, Command, ID string
	New                               bool
}

// pairTarget is the session a worker's send or ask names, or "".
func (t Target) pairTarget(method string) string {
	if method == "ask" {
		return t.To
	}
	return t.Name
}

// Decision is the verdict on one request.
type Decision struct {
	Outcome                     Outcome
	Code, Message, Hint, Reason string
}

// Refusal is the text a refused session reads. session is "" when the caller has no name; role is worker or lead;
// verb is the op verb, as typed after op.
func Refusal(session, role, verb string) (message, hint string) {
	who := "session " + session
	if session == "" {
		who = "this caller"
	}
	return fmt.Sprintf("This needs the chief: %s is a %s and may not run op %s.", who, role, verb),
		`Report to chief: op send chief "…". Do not look for another way.`
}

// Record logs a decision that is not Allow, with status denied.
func (m *Manager) Record(d Decision, c protocol.Caller, method, target, trace string) {
	if d.Outcome == Allow {
		m.settle(m.clock(), method, target)
		return
	}
	if d.Outcome == AskOwner {
		return
	}
	const status = "denied"
	m.remember(m.clock(), c.Role, c.Session, method, target, status)
	_ = m.logger.Log(telemetry.Entry{
		Time:    m.clock(),
		Level:   "warn",
		Msg:     fmt.Sprintf("method %s, caller %s, reason %s, session %q: %s %s", method, c.Role, d.Reason, c.Session, d.Message, d.Hint),
		Op:      "authz.decision",
		Status:  status,
		Trace:   trace,
		Session: c.Session,
	})
}

// AuditShell logs one authz.chief_shell line for a request a chief-started shell makes: which shell,
// who started it, the verb and target, and how the node rated it. No secret or message text goes in.
// c.Node is the node the shell runs on.
func (m *Manager) AuditShell(d Decision, c protocol.Caller, method, target, trace string) {
	outcome, level, status := "allow", "info", "ok"
	switch d.Outcome {
	case AskOwner:
		outcome, level, status = "ask", "warn", "denied"
	case Allow:
	default:
		outcome, level, status = "refuse", "warn", "denied"
	}
	_ = m.logger.Log(telemetry.Entry{
		Time:    m.clock(),
		Level:   level,
		Msg:     fmt.Sprintf("method %s, shell %s/%s, started by %s, target %q, outcome %s", method, c.Node, c.Session, c.ShellStarter, target, outcome),
		Op:      "authz.chief_shell",
		Status:  status,
		Trace:   trace,
		Session: c.Session,
	})
}
