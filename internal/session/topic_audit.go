package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/topic"
)

// The lifecycle audit of a topic: who started, stopped, resumed or killed a session of it, and what the outcome
// was. It is separate from the message log and holds no message text, no secret and no error text.

const (
	auditDefaultPage = 100
	auditMaxPage     = 500
	messageOmitted   = "<message omitted>"
	auditPendingFile = "topic-audit-pending.json"
)

// TopicAuditParams are the params of topic.audit.
type TopicAuditParams struct {
	ID    string `json:"id"`
	After int    `json:"after,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// TopicAuditResult is the answer of topic.audit.
type TopicAuditResult struct {
	ID    string           `json:"id"`
	Lines []topic.AuditRow `json:"lines"`
	Last  int              `json:"last"`
}

// TopicAuditRecordParams are the params of topic.audit.record: a serving node sends the coordinator one row of a
// worker it serves. The row has no number; the coordinator assigns it.
type TopicAuditRecordParams struct {
	ID    string         `json:"id"`
	Entry topic.AuditRow `json:"entry"`
}

// TopicAuditRecordResult is the answer of topic.audit.record.
type TopicAuditRecordResult struct {
	Recorded bool `json:"recorded"`
}

type topicAuditRecorder interface {
	RecordTopicAudit(context.Context, string, TopicAuditRecordParams) (TopicAuditRecordResult, error)
}

func (m *Manager) registerTopicAudit(srv *serve.Server) {
	srv.Handle("topic.audit", m.topicAudit)
	srv.Handle("topic.audit.record", m.topicAuditRecord)
	m.settleAudits()
	m.followAudits()
}

// audited wraps one control handler: it finds the topic of the target, writes an intent row, runs the handler and
// writes the outcome. A request whose target has no topic runs untouched.
func (m *Manager) audited(action string, h serve.Handler) serve.Handler {
	return func(ctx context.Context, req serve.Request) (any, error) {
		id, name, argv, rec := m.auditTarget(action, req)
		if id == "" {
			return h(ctx, req)
		}
		rowAction := action // for this request only: the closure's action is shared by every request
		if action == "slash" {
			rowAction = "stop" // the row names what the command does
		}
		ownerStop := ownerStopRequest(rowAction, req)
		ev, err := m.auditBegin(req.Caller, id, rowAction, m.nodeName()+"/"+name, argv, rec, nil)
		if err != nil {
			if ownerStop {
				m.log("", "topic.audit", "error", "owner stop of "+name+" proceeds with no audit row for topic "+id, "", err)
				return h(ctx, req)
			}
			return nil, err
		}
		out, herr := h(ctx, req)
		if ev.foreign != "" && rec != nil {
			if trash := rec.Trash(); trash != "" {
				ev.dir = trash
			}
		}
		if rowAction == "start" {
			switch r := out.(type) {
			case StartResult:
				ev.row.Target = m.nodeName() + "/" + r.Name
			case TerminalStartResult:
				ev.row.Target = m.nodeName() + "/" + r.Name
			}
		}
		if aerr := m.auditEnd(ev, herr); aerr != nil && herr == nil && !ownerStop {
			return nil, aerr
		}
		return out, herr
	}
}

// ownerStopRequest is the owner's own stop: the one audited action that proceeds when its row cannot be written, so
// a full disk never leaves a runaway topic worker unstoppable. Every other action stays fail-closed.
func ownerStopRequest(rowAction string, req serve.Request) bool {
	if rowAction != "stop" {
		return false
	}
	var p struct {
		OwnerStop bool `json:"owner_stop"`
	}
	_ = json.Unmarshal(req.Params, &p)
	return ownerStopAllowed(req.Caller, p.OwnerStop)
}

// auditTarget reads the request only as far as it needs: the topic, the session name, and for a start the canonical
// command. It returns "" for a request that is not audited.
func (m *Manager) auditTarget(action string, req serve.Request) (id, name string, argv []string, rec *Record) {
	if _, on := m.topics(); !on {
		return "", "", nil, nil
	}
	if action == "start" {
		var p StartParams
		if json.Unmarshal(req.Params, &p) != nil || p.Role == SessionRoleChief {
			return "", "", nil, nil
		}
		id = p.Topic
		if id == "" {
			id = m.leadTopicOf(req.Caller)
		}
		if !topic.ValidID(id) || !m.localTopic(id) {
			return "", "", nil, nil // an unknown topic is the start's own not_found
		}
		return id, p.Name, m.startArgv(p, id), nil
	}
	var p struct {
		Name    string `json:"name"`
		Command string `json:"command"`
	}
	if json.Unmarshal(req.Params, &p) != nil || p.Name == "" || ValidName(p.Name) != nil {
		return "", "", nil, nil
	}
	if action == "slash" {
		if protocol.SlashVerb(p.Command) != "stop" {
			return "", "", nil, nil
		}
	}
	r, _, err := m.Lookup(p.Name)
	if err != nil {
		return "", "", nil, nil
	}
	id = topicOfSession(r)
	if id != "" && !m.localTopic(id) && r.Meta().TopicReplyNode == "" {
		return "", "", nil, nil // a topic this node does not hold and no coordinator owns: nothing to audit into
	}
	return id, p.Name, nil, r
}

// topicOfSession is the topic an action on rec belongs to: the topic its PM leads, its current binding, or the last
// topic it was bound to, so a kill after a close still names the topic.
func topicOfSession(rec *Record) string {
	meta := rec.Meta()
	for _, id := range []string{meta.LeadOf, meta.Topic, meta.LastTopic} {
		if id != "" {
			return id
		}
	}
	return ""
}

// startArgv is the canonical command of a start, built from the validated request: never from a shell, and never
// holding the message, the secrets, the environment, credentials or the tool's raw arguments.
func (m *Manager) startArgv(p StartParams, topicID string) []string {
	argv := []string{"op", "start", "local", p.Tool.Name, "--dir", p.Dir, "--name", p.Name}
	if p.StallMS > 0 {
		argv = append(argv, "--stall", (time.Duration(p.StallMS) * time.Millisecond).String())
	}
	if p.IdleMS > 0 {
		argv = append(argv, "--idle", (time.Duration(p.IdleMS) * time.Millisecond).String())
	}
	if p.Model != "" {
		argv = append(argv, "--model", p.Model)
	}
	if p.Effort != "" {
		argv = append(argv, "--effort", p.Effort)
	}
	if topicID != "" {
		argv = append(argv, "--topic", topicID)
	}
	if p.Agent != nil {
		argv = append(argv, "--agent", p.Agent.Name)
	}
	if p.Role != "" {
		argv = append(argv, "--role", p.Role)
	}
	if p.Message != "" {
		argv = append(argv, messageOmitted)
	}
	if len(strings.Join(argv, " ")) > 1024 {
		return []string{"op", "start", "local", p.Tool.Name, messageOmitted}
	}
	return argv
}

// auditEvent is one action in flight: its topic, its row so far, and where the rows go.
type auditEvent struct {
	topic   string
	row     topic.AuditRow
	foreign string // the coordinator node when the topic lives on another node; "" for a local topic
	dir     string // the worker's record folder, where a foreign row waits for delivery
}

func newEventID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (m *Manager) auditActor(c protocol.Caller) topic.Actor {
	node := c.Node
	if node == "" || c.Carrier != protocol.CarrierTailnet {
		node = m.nodeName()
	}
	role := c.Role
	if c.Human || c.Internal {
		role = protocol.RoleOperator
	}
	return topic.Actor{Role: role, Node: node, Session: c.Session}
}

func auditRefused(id string) error {
	return &protocol.Error{Code: protocol.CodeFailed, Message: "cannot append topic audit for " + id}
}

// auditBegin writes the intent row of an action. A local topic that cannot take it refuses the action before it runs.
func (m *Manager) auditBegin(c protocol.Caller, id, action, target string, argv []string, rec *Record, by *topic.Actor) (*auditEvent, error) {
	ev := &auditEvent{topic: id, row: topic.AuditRow{
		EventID: newEventID(), Actor: m.auditActor(c), Action: action, Target: target, Outcome: "pending", Argv: argv, InitiatedBy: by,
	}}
	if rec != nil && rec.Meta().TopicReplyNode != "" && !m.localTopic(id) {
		ev.foreign, ev.dir = rec.Meta().TopicReplyNode, rec.Dir()
		return ev, nil // a foreign row is queued with its outcome, in one row
	}
	if _, err := topic.OpenAudit(m.stateDir()).Append(id, ev.row); err != nil {
		m.log("", "topic.audit", "error", "cannot append topic audit for "+id, "", err)
		return nil, auditRefused(id)
	}
	return ev, nil
}

func (m *Manager) localTopic(id string) bool {
	s, on := m.topics()
	if !on {
		return false
	}
	_, err := s.Get(id)
	return err == nil
}

// auditCode is the stable code of an outcome: a protocol code, never the error's text.
func auditCode(err error) (outcome, reason string) {
	if err == nil {
		return "ok", ""
	}
	var perr *protocol.Error
	if errors.As(err, &perr) {
		if perr.Code == protocol.CodeForbidden {
			return "denied", perr.Code
		}
		return "failed", perr.Code
	}
	return "failed", protocol.CodeFailed
}

// auditEnd writes the outcome of an action. If it cannot, it fails naming the target and action and leaves the
// intent row, which node start settles from the session's real state.
func (m *Manager) auditEnd(ev *auditEvent, actionErr error) error {
	ev.row.Outcome, ev.row.Reason = auditCode(actionErr)
	if ev.foreign != "" {
		if err := m.queueAudit(ev); err != nil {
			m.log("", "topic.audit", "error", "cannot queue topic audit for "+ev.topic, "", err)
			return m.auditEndFailed(ev)
		}
		m.retryAudits(context.Background())
		return nil
	}
	if _, err := topic.OpenAudit(m.stateDir()).Append(ev.topic, ev.row); err != nil {
		m.log("", "topic.audit", "error", "cannot append topic audit for "+ev.topic, "", err)
		return m.auditEndFailed(ev)
	}
	return nil
}

func (m *Manager) auditEndFailed(ev *auditEvent) error {
	return &protocol.Error{Code: protocol.CodeFailed,
		Message: fmt.Sprintf("%s of %s ran but its audit row for topic %s was not written", ev.row.Action, ev.row.Target, ev.topic)}
}

// stopMemberAudited stops one member for an explicit close, with a row for the closer. A member that already ended
// gets no row.
func (m *Manager) stopMemberAudited(ctx context.Context, by protocol.Caller, id, name string, stop func() error) error {
	rec, run, err := m.Lookup(name)
	if err != nil || run == nil {
		return stop()
	}
	ev, err := m.auditBegin(by, id, "stop", m.nodeName()+"/"+name, nil, rec, nil)
	if err != nil {
		return err
	}
	serr := stop()
	if aerr := m.auditEnd(ev, serr); aerr != nil && serr == nil {
		return aerr
	}
	return serr
}

func (m *Manager) topicAudit(_ context.Context, req serve.Request) (any, error) {
	p := TopicAuditParams{Limit: auditDefaultPage}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ID == "" || p.After < 0 {
		return nil, badParams(`topic.audit params are {"id", "after", "limit"}`)
	}
	if p.Limit == 0 {
		p.Limit = auditDefaultPage
	}
	if p.Limit < 1 || p.Limit > auditMaxPage {
		return nil, badParams("limit is 1 to %d", auditMaxPage)
	}
	if _, err := m.topicStore(); err != nil {
		return nil, err
	}
	rows, err := topic.OpenAudit(m.stateDir()).Read(p.ID, p.After, p.Limit)
	if errors.Is(err, topic.ErrNotFound) {
		return nil, noTopic(p.ID)
	}
	if err != nil {
		return nil, topicFailed(err)
	}
	res := TopicAuditResult{ID: p.ID, Lines: rows, Last: p.After}
	if len(rows) > 0 {
		res.Last = rows[len(rows)-1].N
	}
	return res, nil
}

var (
	auditActions  = map[string]bool{"start": true, "stop": true, "resume": true, "kill": true}
	auditOutcomes = map[string]bool{"ok": true, "denied": true, "failed": true, "pending": true}
	auditReason   = regexp.MustCompile(`^[a-z_]{1,32}$`)
)

// auditSenderOf is coordinatorOf, and also a worker or host node, which records the audit rows of its own sessions.
func auditSenderOf(c protocol.Caller) (string, error) {
	if (c.WorkerNode() || c.HostNode()) && c.Node != "" {
		return c.Node, nil
	}
	return coordinatorOf(c)
}

// topicAuditRecord takes one row from the node that serves a worker of this topic. Only an authenticated
// peer may send it, only for a worker of its own node that the topic lists, and the node numbers it. The argv of a
// peer is never taken.
func (m *Manager) topicAuditRecord(_ context.Context, req serve.Request) (any, error) {
	var p TopicAuditRecordParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ID == "" || p.Entry.EventID == "" {
		return nil, badParams(`topic.audit.record params are {"id", "entry"}`)
	}
	node, err := auditSenderOf(req.Caller)
	if err != nil {
		return nil, err
	}
	e := p.Entry
	if !auditActions[e.Action] || !auditOutcomes[e.Outcome] || (e.Reason != "" && !auditReason.MatchString(e.Reason)) ||
		!strings.HasPrefix(e.Target, node+"/") || len(e.Target) > 200 {
		return nil, badParams("invalid audit entry")
	}
	s, err := m.topicStore()
	if err != nil {
		return nil, err
	}
	rec, err := s.Get(p.ID)
	if errors.Is(err, topic.ErrNotFound) {
		return nil, noTopic(p.ID)
	}
	if err != nil {
		return nil, topicFailed(err)
	}
	listed := false
	for _, part := range rec.Participants {
		listed = listed || part.Session == e.Target
	}
	if !listed {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "the topic does not list that worker"}
	}
	clean := topic.AuditRow{EventID: e.EventID, Time: e.Time, Actor: e.Actor, Action: e.Action, Target: e.Target, Outcome: e.Outcome, Reason: e.Reason}
	if _, err := topic.OpenAudit(m.stateDir()).Append(p.ID, clean); err != nil {
		return nil, topicFailed(err)
	}
	return TopicAuditRecordResult{Recorded: true}, nil
}

// settleAudits runs at node start, before audit reads are served: an intent row with no outcome gets one from the
// session's real state.
func (m *Manager) settleAudits() {
	s, on := m.topics()
	if !on {
		return
	}
	recs, err := s.List()
	if err != nil {
		return
	}
	a := topic.OpenAudit(m.stateDir())
	for _, t := range recs {
		rows, err := a.Read(t.ID, 0, 1<<30)
		if err != nil {
			continue
		}
		done := map[string]bool{}
		for _, r := range rows {
			if r.Outcome != "pending" {
				done[r.EventID] = true
			}
		}
		for _, r := range rows {
			if r.Outcome != "pending" || done[r.EventID] {
				continue
			}
			final := r
			final.Outcome, final.Reason = "failed", "recovered"
			if m.actionHappened(r) {
				final.Outcome, final.Reason = "ok", ""
			}
			if _, err := a.Append(t.ID, final); err != nil {
				m.log("", "topic.audit", "error", "cannot settle topic audit for "+t.ID, "", err)
			}
		}
	}
}

// actionHappened reads the session's real state for an action that has no outcome row.
func (m *Manager) actionHappened(r topic.AuditRow) bool {
	name := strings.TrimPrefix(r.Target, m.nodeName()+"/")
	rec, run, err := m.Lookup(name)
	switch r.Action {
	case "start":
		return err == nil
	case "resume":
		return err == nil && run != nil
	case "stop":
		return err == nil && run == nil && rec.Status().State.Ended()
	case "kill":
		return err != nil
	}
	return false
}

var auditQueueMu sync.Mutex

type pendingAudit struct {
	Node  string         `json:"node"`
	ID    string         `json:"id"`
	Entry topic.AuditRow `json:"entry"`
}

type pendingAudits struct {
	Pending []pendingAudit `json:"pending"`
}

// queueAudit keeps a foreign row in the worker's folder until its coordinator has it.
func (m *Manager) queueAudit(ev *auditEvent) error {
	auditQueueMu.Lock()
	defer auditQueueMu.Unlock()
	path := filepath.Join(ev.dir, auditPendingFile)
	var q pendingAudits
	if err := readJSON(path, &q); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ev.row.Time = time.Now().UTC()
	q.Pending = append(q.Pending, pendingAudit{Node: ev.foreign, ID: ev.topic, Entry: ev.row})
	return writeJSON(path, q)
}

// retryAudits delivers the queued foreign rows. A row the coordinator keeps refusing for good is dropped; any other
// failure keeps it for the next signal.
func (m *Manager) retryAudits(ctx context.Context) {
	m.notices.mu.Lock()
	recorder, ok := m.notices.peers.(topicAuditRecorder)
	m.notices.mu.Unlock()
	if !ok {
		return
	}
	m.mu.Lock()
	records := append([]*Record(nil), m.records...)
	m.mu.Unlock()
	for _, r := range records {
		dir := r.Dir()
		if trash := r.Trash(); trash != "" {
			dir = trash
		}
		path := filepath.Join(dir, auditPendingFile)
		auditQueueMu.Lock()
		var q pendingAudits
		err := readJSON(path, &q)
		auditQueueMu.Unlock()
		if err != nil {
			continue
		}
		for _, item := range q.Pending {
			_, err := recorder.RecordTopicAudit(ctx, item.Node, TopicAuditRecordParams{ID: item.ID, Entry: item.Entry})
			if err != nil && !permanentRefusal(err) {
				m.log(r.Name(), "topic.audit", "error", "queued topic audit not delivered", "", err)
				continue
			}
			auditQueueMu.Lock()
			var cur pendingAudits
			if readJSON(path, &cur) == nil {
				kept := cur.Pending[:0]
				for _, p := range cur.Pending {
					if p.Entry.EventID != item.Entry.EventID || p.Entry.Outcome != item.Entry.Outcome {
						kept = append(kept, p)
					}
				}
				cur.Pending = kept
				_ = writeJSON(path, cur)
			}
			auditQueueMu.Unlock()
		}
	}
}

// followAudits delivers queued rows on node start and at each state change, as the reply queue does.
func (m *Manager) followAudits() {
	w := m.feed.follow()
	stop := m.stopSignal()
	go func() {
		defer w.close()
		ctx, cancel := m.cancelOnStop(context.Background(), stop)
		defer cancel()
		for {
			m.retryAudits(ctx)
			select {
			case <-stop:
				return
			case <-w.wake():
				w.take()
			}
		}
	}()
}

type askerKey struct{}

// askedBy carries the caller of a topic command in the context, so the direct audit calls below it (the PM start of
// topic.new and the stops of topic.done) can name who asked without a new parameter on every function in between.
func (m *Manager) askedBy(h serve.Handler) serve.Handler {
	return func(ctx context.Context, req serve.Request) (any, error) {
		return h(context.WithValue(ctx, askerKey{}, req.Caller), req)
	}
}

// askerOf is the caller askedBy stored; an internal caller when none was.
func askerOf(ctx context.Context) protocol.Caller {
	if c, ok := ctx.Value(askerKey{}).(protocol.Caller); ok {
		return c
	}
	return protocol.Caller{Carrier: "pipe", Role: protocol.RoleChief, Internal: true}
}

// rememberBinding records the topic of a worker bound by its coordinator as its last topic, so a later stop or kill on
// this node still names it.
func (m *Manager) rememberBinding(h serve.Handler) serve.Handler {
	return func(ctx context.Context, req serve.Request) (any, error) {
		out, err := h(ctx, req)
		var p TopicBindParams
		if err == nil && json.Unmarshal(req.Params, &p) == nil {
			if rec, _, lerr := m.Lookup(p.Name); lerr == nil {
				_ = rec.updateMeta(func(mt *Meta) { mt.LastTopic = p.ID })
			}
		}
		return out, err
	}
}

// auditedRemoteStop audits topic.stop on the serving node: the row names the coordinator as actor and waits for it.
func (m *Manager) auditedRemoteStop(h serve.Handler) serve.Handler {
	return func(ctx context.Context, req serve.Request) (any, error) {
		var p TopicStopParams
		if _, err := coordinatorOf(req.Caller); err != nil || json.Unmarshal(req.Params, &p) != nil || p.ID == "" || p.Name == "" {
			return h(ctx, req) // not the coordinator: the handler refuses it and nothing is audited
		}
		rec, _, lerr := m.Lookup(p.Name)
		if lerr != nil {
			return h(ctx, req)
		}
		ev, err := m.auditBegin(req.Caller, p.ID, "stop", m.nodeName()+"/"+p.Name, nil, rec, nil)
		if err != nil {
			return nil, err
		}
		out, herr := h(ctx, req)
		if aerr := m.auditEnd(ev, herr); aerr != nil && herr == nil {
			return nil, aerr
		}
		return out, herr
	}
}
