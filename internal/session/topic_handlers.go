package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/agent"
	"barelyworkingcode/operator/internal/chiefdir"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/topic"
)

func (m *Manager) registerTopic(srv *serve.Server) {
	srv.Handle("topic.new", m.askedBy(m.topicNew))
	srv.Handle("topic.show", m.topicShow)
	srv.Handle("topic.join", m.topicJoin)
	srv.Handle("topic.ls", m.topicLs)
	srv.Handle("topic.done", m.askedBy(m.topicDone))
	srv.Handle("topic.reopen", m.askedBy(m.topicReopen))
	srv.Handle("topic.release", m.topicRelease)
	srv.Handle("topic.rename", m.topicRename)
	srv.Handle("topic.members", m.topicMembers)
	m.registerTopicLog(srv)
	m.registerTopicLifecycle(srv)
	m.registerTopicAudit(srv)
}

// TopicParams are the params of topic.show and topic.done; topic.new takes a title and topic.rename both.
type TopicParams struct {
	ID    string `json:"id,omitempty"`
	Title string `json:"title,omitempty"`
	// Join, topic.new and topic.join: a worker on another node ("<host>/<name>") that this node records as a participant,
	// so a worker started on a lab host shows in the rail of the node whose page the owner reads.
	Join *topic.Participant `json:"join,omitempty"`
	// Session, topic.release only: a worker on another node ("<host>/<name>") that was killed there.
	Session string `json:"session,omitempty"`
	// Force, topic.done only: discard unpushed or uncommitted work in the topic's containers.
	Force bool `json:"force,omitempty"`
}

// TopicsResult is the answer of topic.ls.
type TopicsResult struct {
	Topics []topic.Record `json:"topics"`
}

// topicStore is the store for a topic method, or the error that names why there is none.
func (m *Manager) topicStore() (*topic.Store, error) {
	s, on := m.topics()
	if !on {
		return nil, noTopicStore(m.stateDir())
	}
	return s, nil
}

func noTopicStore(dir string) *protocol.Error {
	return &protocol.Error{
		Code:    protocol.CodeFailed,
		Message: "cannot open the topic store",
		Hint:    "check the permissions of " + filepath.Join(dir, "topics"),
	}
}

func noTopic(id string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("no topic %s on this node", id), Hint: "run: op topic ls"}
}

func topicFailed(err error) error {
	if errors.Is(err, topic.ErrNotFound) {
		return err
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error()}
}

// topicByID reads the params of a topic method that names one topic, and opens the store.
func (m *Manager) topicByID(req serve.Request, method string, wantTitle bool) (*topic.Store, TopicParams, error) {
	var p TopicParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ID == "" || (wantTitle && topic.CleanTitle(p.Title) == "") {
		if wantTitle {
			return nil, p, badParams(`%s params are {"id", "title"}`, method)
		}
		return nil, p, badParams(`%s params are {"id"}`, method)
	}
	s, err := m.topicStore()
	if err != nil {
		return nil, p, err
	}
	return s, p, nil
}

// TopicNewParams creates a PM or registers a remote participant for its existing PM.
type TopicNewParams struct {
	TopicParams
	Workflow string          `json:"workflow,omitempty"`
	Issue    int             `json:"issue,omitempty"`
	Agent    *agent.Snapshot `json:"agent,omitempty"`
	Brief    string          `json:"brief,omitempty"`
	Post     string          `json:"post,omitempty"`
	Project  string          `json:"project,omitempty"`
	Tool     string          `json:"tool,omitempty"`
	Model    string          `json:"model,omitempty"`
	Effort   string          `json:"effort,omitempty"`
	Quote    *Quote          `json:"quote,omitempty"`
}

var workflowForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ValidateTopicBrief checks the optional first assignment before creation.
func ValidateTopicBrief(workflow string, issue int) error {
	if workflow == "" {
		return nil
	}
	if !workflowForm.MatchString(workflow) {
		return fmt.Errorf("workflow must be a name of 1 to 64 letters, digits, underscores or hyphens")
	}
	if issue <= 0 {
		return fmt.Errorf("issue must be a positive integer")
	}
	return nil
}

func (m *Manager) topicNew(ctx context.Context, req serve.Request) (any, error) {
	var p TopicNewParams
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(req.Params, &fields); err != nil {
		return nil, badParams(`topic.new params are {"title", "workflow", "issue"}`)
	}
	if raw, ok := fields["issue"]; ok {
		var issue int
		if string(raw) == "null" || json.Unmarshal(raw, &issue) != nil {
			return nil, badParams("issue must be a positive integer")
		}
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || topic.CleanTitle(p.Title) == "" {
		return nil, badParams(`topic.new params are {"title", "workflow", "issue"}`)
	}
	joining := p.Join != nil && m.leadTopicOf(req.Caller) != ""
	if p.Join != nil && !joining {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "topic.new join requires the topic PM; use topic.join for an existing topic"}
	}
	if !joining {
		if err := m.leadNewRefusal(req.Caller, req.Trace); err != nil {
			return nil, err
		}
	}
	if p.Join != nil && (p.Join.Session == "" || len(p.Join.Session) > 200 || len(p.Join.Harness) > 64 ||
		strings.HasPrefix(p.Join.Session, m.nodeName()+"/")) {
		return nil, badParams(`topic.new join is {"session": "<other node>/<name>", "harness"}`)
	}
	s, err := m.topicStore()
	if err != nil {
		return nil, err
	}
	_, hasWorkflow := fields["workflow"]
	_, hasIssue := fields["issue"]
	_, hasAgent := fields["agent"]
	_, hasBrief := fields["brief"]
	_, hasProject := fields["project"]
	_, hasTool := fields["tool"]
	_, hasModel := fields["model"]
	_, hasEffort := fields["effort"]
	if joining && (hasTool || hasModel || hasEffort) {
		return nil, badParams("tool, model and effort are not allowed on a join")
	}
	if joining && hasProject {
		return nil, badParams("project is not allowed on a join")
	}
	if joining && (hasAgent || hasBrief) {
		return nil, badParams("agent and brief are not allowed on a join")
	}
	if hasTool && !chiefdir.ValidTool(p.Tool) {
		return nil, &protocol.Error{
			Code:    protocol.CodeBadParams,
			Message: fmt.Sprintf("unknown lead tool %q", p.Tool),
			Hint:    "pass one of " + strings.Join(chiefdir.Tools, ", "),
		}
	}
	if hasModel && (p.Model == "" || ValidModel(p.Model) != nil) {
		return nil, &protocol.Error{
			Code:    protocol.CodeBadParams,
			Message: fmt.Sprintf("%q is not a model name", p.Model),
			Hint:    "pass one model name of letters, digits and . _ : / @ [ ] -, not starting with a dash",
		}
	}
	if hasBrief && (len(p.Brief) == 0 || len(p.Brief) > 65536 || !utf8.ValidString(p.Brief)) {
		return nil, badParams("brief must be valid UTF-8 of 1 to 65536 bytes")
	}
	if _, hasQuote := fields["quote"]; hasQuote {
		if !hasBrief {
			return nil, badParams("quote requires brief")
		}
		q, err := m.checkQuote(p.Quote)
		if err != nil {
			return nil, err
		}
		p.Quote = q
	}
	_, hasPost := fields["post"]
	if hasPost && (hasBrief || hasWorkflow || hasIssue || hasAgent || p.Join != nil) {
		return nil, badParams("post cannot be combined with brief, workflow, issue, agent or join")
	}
	if hasPost && (len(p.Post) == 0 || len(p.Post) > 65536 || !utf8.ValidString(p.Post)) {
		return nil, badParams("post must be valid UTF-8 of 1 to 65536 bytes")
	}
	if p.Agent != nil {
		if err := p.Agent.Verify(); err != nil {
			return nil, badParams("agent: %v", err)
		}
	}
	if joining && (hasWorkflow || hasIssue) {
		return nil, badParams("workflow and issue are not allowed on a join")
	}
	if hasWorkflow && !hasIssue {
		return nil, badParams("--workflow requires --issue")
	}
	if hasWorkflow && !workflowForm.MatchString(p.Workflow) {
		return nil, badParams("workflow must be a name of 1 to 64 letters, digits, underscores or hyphens")
	}
	if hasIssue && p.Issue <= 0 {
		return nil, badParams("issue must be a positive integer")
	}
	if err := ValidateTopicBrief(p.Workflow, p.Issue); err != nil {
		return nil, badParams("%s", err)
	}
	// A brief that opens with @<project> binds the topic to that project: a one-node project's worker leads it, any
	// other project gets a PM that knows it.
	projectDir := ""
	if hasBrief && !hasProject && !hasWorkflow && !hasIssue && !hasAgent && !joining {
		if proj, rest, ok := m.atProject(p.Brief); ok {
			if p.Quote == nil && !hasTool && !hasModel && !hasEffort && runsDirect(proj) {
				return m.openDirect(ctx, s, req, p.Title, proj, rest)
			}
			p.Project, p.Brief = proj.Name, rest
			if proj.Scope != project.ScopeGlobal && m.onThisNode(proj) {
				if projectDir, err = m.resolveProjectDir(proj); err != nil {
					return nil, err
				}
			}
		}
	}
	if hasProject {
		if err := project.ValidName(p.Project); err != nil {
			return nil, badParams("%v", err)
		}
		proj, err := m.loadProject(p.Project)
		if err != nil {
			return nil, err
		}
		if proj.Scope != project.ScopeGlobal {
			projectDir, err = m.resolveProjectDir(proj)
			if err != nil {
				return nil, err
			}
		}
	}
	if lead := m.leadTopicOf(req.Caller); joining && lead != "" {
		if _, closing := closingTopics.Load(closingKey(m, lead)); closing {
			return nil, topicClosingError(lead)
		}
		if err := s.Touch(lead, *p.Join, time.Time{}); err != nil {
			return nil, topicFailed(err)
		}
		rec, err := s.Get(lead)
		if err != nil {
			return nil, topicFailed(err)
		}
		m.log("", "topic.new", "info", fmt.Sprintf("topic %s joined by %s for its lead %s", lead, p.Join.Session, req.Caller.Session), req.Trace, nil)
		return rec, nil
	}
	resolved, err := m.resolveLeadConfig(ctx, p.Tool, p.Model, p.Effort, hasEffort)
	if err != nil {
		return nil, err
	}
	refID := ""
	if p.Project != "" && p.Issue != 0 {
		refID = topic.RefID(p.Project, p.Issue)
	}
	rec, existed, err := s.New(p.Title, refID)
	if err != nil {
		return nil, topicFailed(err)
	}
	if existed {
		req.Params, _ = json.Marshal(TopicParams{ID: rec.ID})
		return m.topicReopen(ctx, req)
	}
	if p.Issue != 0 || p.Project != "" || p.Tool != "" || p.Model != "" || p.Effort != "" {
		rec, err = s.Update(rec.ID, func(r *topic.Record) {
			r.Workflow, r.Issue = p.Workflow, p.Issue
			r.Project, r.ProjectDir = p.Project, projectDir
			r.LeadTool, r.LeadModel, r.LeadEffort = p.Tool, p.Model, p.Effort
		})
		if err != nil {
			return nil, topicFailed(err)
		}
	}
	if hasPost {
		return m.openPost(ctx, rec, p.Post, req)
	}
	if rec, err = m.leadNewTopic(ctx, s, rec, req.Trace, leadOpts{Agent: p.Agent, Brief: p.Brief, Quote: p.Quote, Resolved: &resolved}); err != nil {
		return nil, err
	}
	if p.Join != nil {
		if err := s.Touch(rec.ID, *p.Join, time.Time{}); err != nil {
			return nil, topicFailed(err)
		}
		if rec, err = s.Get(rec.ID); err != nil {
			return nil, topicFailed(err)
		}
	}
	m.log("", "topic.new", "info", fmt.Sprintf("topic %s opened", rec.ID), req.Trace, nil)
	return rec, nil
}

// checkQuote answers q with From set from its row when q.Text is 1 to 4096 bytes of the text of message row q.N in the
// log of topic q.Post.
func (m *Manager) checkQuote(q *Quote) (*Quote, error) {
	refused := &protocol.Error{
		Code:    protocol.CodeBadParams,
		Message: "quote must name a message row of this node's topics and hold 1 to 4096 bytes of its text",
		Hint:    "select text from one message and quote again",
	}
	if q == nil || !topic.ValidID(q.Post) || q.N < 1 || len(q.Text) == 0 || len(q.Text) > 4096 || !utf8.ValidString(q.Text) {
		return nil, refused
	}
	rows, err := topic.OpenLog(m.stateDir()).Read(q.Post, q.N-1, 1)
	if err != nil || len(rows) != 1 || rows[0].N != q.N || rows[0].Kind != "message" || !strings.Contains(rows[0].Text, q.Text) {
		return nil, refused
	}
	from := rows[0].From
	if from == "" {
		from = "operator"
	}
	return &Quote{Post: q.Post, N: q.N, From: from, Text: q.Text}, nil
}

// leadNewTopic gives a topic this call just allocated its PM. A failure closes the topic, so none is left half
// made, and is the answer. A topic that was already returned to a caller never takes this path.
func (m *Manager) leadNewTopic(ctx context.Context, s *topic.Store, rec topic.Record, trace string, o leadOpts) (topic.Record, error) {
	out, err := m.attachLead(ctx, s, rec, trace, o)
	if err == nil {
		return out, nil
	}
	if _, cerr := m.closeTopic(ctx, rec.ID, "lead failed", false); cerr != nil {
		m.log("", "topic.done", "error", "cannot close topic "+rec.ID+" after its lead failed", trace, cerr)
	}
	return topic.Record{}, err
}

// openPost leaves a new topic with no PM and logs the post as its first row; the owner's first send starts the PM.
// A post that cannot be logged closes the topic.
func (m *Manager) openPost(ctx context.Context, rec topic.Record, post string, req serve.Request) (topic.Record, error) {
	ln := topic.Line{Kind: "message", Time: time.Now().UTC(), ID: postID(rec.ID), Text: post, From: "operator", To: "operator", ToSession: "operator"}
	if req.Caller.Role == protocol.RoleChief {
		ln.FromSession = m.nodeName() + "/" + req.Caller.Session
		ln.From = ln.FromSession
	}
	if _, err := topic.OpenLog(m.stateDir()).Append(rec.ID, ln); err != nil {
		if _, cerr := m.closeTopic(ctx, rec.ID, "post failed", false); cerr != nil {
			m.log("", "topic.done", "error", "cannot close topic "+rec.ID+" after its post failed", req.Trace, cerr)
		}
		return topic.Record{}, topicFailed(err)
	}
	m.log("", "topic.new", "info", fmt.Sprintf("topic %s opened as a post", rec.ID), req.Trace, nil)
	return rec, nil
}

func postID(id string) string { return "post/" + id }

// deliverPost gives a post's new PM the post text as its first message, from the post row's author, before any owner
// message. A topic with no post row gets nothing.
func (m *Manager) deliverPost(ctx context.Context, id, lead, trace string) error {
	post, ok := m.postRow(id)
	if !ok {
		return nil
	}
	rec, run, err := m.Lookup(lead)
	if err != nil {
		return err
	}
	author := protocol.Caller{Carrier: "pipe", Role: protocol.RoleOperator, Human: true}
	if _, name, found := strings.Cut(post.FromSession, "/"); found {
		author = protocol.Caller{Carrier: "pipe", Role: protocol.RoleChief, Session: name}
	}
	if author.Role == protocol.RoleOperator {
		notePost(rec, post.Text)
	}
	_, err = m.deliverMsg(ctx, rec, run, post.Text, nil, serve.Request{Method: "send", Caller: author, Trace: trace}, "", id, false, false)
	return err
}

// attachLead starts the PM of rec and records it. A failure leaves the topic open with the lead it had.
func (m *Manager) attachLead(ctx context.Context, s *topic.Store, rec topic.Record, trace string, o leadOpts) (topic.Record, error) {
	prior := rec.Lead
	name, err := m.startLead(ctx, rec, trace, o)
	if err == nil {
		var out topic.Record
		if out, err = s.Update(rec.ID, func(r *topic.Record) { r.Lead = name }); err != nil {
			err = topicFailed(err)
		} else if err = m.deliverPost(ctx, rec.ID, name, trace); err == nil {
			return out, nil
		}
		rec.Lead = name
		if serr := m.stopLead(ctx, rec); serr != nil {
			m.log(name, "topic.lead", "error", "cannot stop the lead of topic "+rec.ID, trace, serr)
		}
	}
	if _, uerr := s.Update(rec.ID, func(r *topic.Record) { r.Lead = prior }); uerr != nil {
		m.log("", "topic.lead", "error", "cannot restore the lead of topic "+rec.ID, trace, uerr)
	}
	return topic.Record{}, err
}

func (m *Manager) topicShow(_ context.Context, req serve.Request) (any, error) {
	var named TopicParams
	if json.Unmarshal(req.Params, &named) == nil && named.ID == "" {
		return m.leadTopicRecord(req)
	}
	s, p, err := m.topicByID(req, "topic.show", false)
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
	return rec, nil
}

// leadTopicRecord answers topic.show without an id: the topic the caller leads, for a PM; bad params for anyone else.
func (m *Manager) leadTopicRecord(req serve.Request) (any, error) {
	id := m.leadTopicOf(req.Caller)
	if id == "" {
		return nil, badParams(`topic.show params are {"id"}`)
	}
	s, err := m.topicStore()
	if err != nil {
		return nil, err
	}
	rec, err := s.Get(id)
	if err != nil {
		return nil, topicFailed(err)
	}
	return rec, nil
}

func (m *Manager) topicJoin(_ context.Context, req serve.Request) (any, error) {
	var p TopicParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ID == "" || p.Join == nil ||
		p.Join.Session == "" || len(p.Join.Session) > 200 || len(p.Join.Harness) > 64 ||
		strings.HasPrefix(p.Join.Session, m.nodeName()+"/") {
		return nil, badParams(`topic.join params are {"id", "join": {"session", "harness"}}`)
	}
	if !localOperatorOrChief(req.Caller) {
		return nil, &protocol.Error{Code: protocol.CodeForbidden,
			Message: "only the operator or a chief on this node may join a session to a topic",
			Hint:    "ask your operator: op ask \"…\""}
	}
	if own := m.leadTopicOf(req.Caller); own != "" && own != p.ID {
		return nil, leadOwnTopicOnly()
	}
	s, err := m.topicStore()
	if err != nil {
		return nil, err
	}
	if _, closing := closingTopics.Load(closingKey(m, p.ID)); closing {
		return nil, topicClosingError(p.ID)
	}
	if _, err := s.Update(p.ID, func(r *topic.Record) {
		if r.Status == topic.StatusDone {
			r.Status, r.ClosedAt = topic.StatusOpen, time.Time{}
		}
		for i := range r.Participants {
			if r.Participants[i].Session == p.Join.Session {
				if r.Participants[i].Harness == "" {
					r.Participants[i].Harness = p.Join.Harness
				}
				return
			}
		}
		r.Participants = append(r.Participants, *p.Join)
	}); errors.Is(err, topic.ErrNotFound) {
		return nil, noTopic(p.ID)
	} else if err != nil {
		return nil, topicFailed(err)
	}
	rec, err := s.Get(p.ID)
	if err != nil {
		return nil, topicFailed(err)
	}
	return rec, nil
}

func (m *Manager) topicLs(_ context.Context, _ serve.Request) (any, error) {
	s, err := m.topicStore()
	if err != nil {
		return nil, err
	}
	recs, err := s.List()
	if err != nil {
		return nil, topicFailed(err)
	}
	return TopicsResult{Topics: recs}, nil
}

func (m *Manager) topicDone(ctx context.Context, req serve.Request) (any, error) {
	if !localOperatorOrChief(req.Caller) {
		return nil, &protocol.Error{Code: protocol.CodeForbidden,
			Message: "only the operator or a chief on this node may close a topic",
			Hint:    "run: op owner login"}
	}
	_, p, err := m.topicByID(req, "topic.done", false)
	if err != nil {
		return nil, err
	}
	rec, err := m.closeTopic(ctx, p.ID, "operator", p.Force)
	var perr *protocol.Error
	if errors.Is(err, topic.ErrNotFound) {
		return nil, noTopic(p.ID)
	}
	if errors.As(err, &perr) {
		return nil, perr
	}
	if err != nil {
		return nil, topicFailed(err)
	}
	return rec, nil
}

// topicReopen moves a done topic back to open and holds it open until an explicit close. A stopped PM resumes on its earlier session; a gone one is cleared.
func (m *Manager) topicReopen(ctx context.Context, req serve.Request) (any, error) {
	s, p, err := m.topicByID(req, "topic.reopen", false)
	if err != nil {
		return nil, err
	}
	if !localOperatorOrChief(req.Caller) {
		return nil, &protocol.Error{Code: protocol.CodeForbidden,
			Message: "only the operator or a chief on this node may reopen a topic",
			Hint:    "ask your operator: op ask \"…\""}
	}
	cur, err := s.Get(p.ID)
	if errors.Is(err, topic.ErrNotFound) {
		return nil, noTopic(p.ID)
	}
	if err != nil {
		return nil, topicFailed(err)
	}
	var reopenOpts leadOpts
	if cur.Lead == "" {
		if err := leadCallerRefusal(req.Caller); err != nil {
			return nil, err
		}
		// A refused reopen leaves the legacy topic and its workers as they were.
		resolved, err := m.resolveLeadConfig(ctx, cur.LeadTool, cur.LeadModel, cur.LeadEffort, cur.LeadEffort != "")
		if err != nil {
			return nil, err
		}
		reopenOpts.Resolved = &resolved
		if _, err := m.leadStartParams(ctx, cur, reopenOpts); err != nil {
			return nil, err
		}
	}
	resumeLead, leadGone := false, false
	if cur.Status == topic.StatusDone && cur.Lead != "" {
		if lead, _, lerr := m.Lookup(cur.Lead); lerr != nil {
			leadGone = true
		} else if lead.Status().State.Ended() {
			resumeLead = true
		}
	}
	if resumeLead {
		if err := m.reopenRefusal(req.Caller); err != nil {
			return nil, err
		}
	}
	reopened := false
	rec, err := s.Update(p.ID, func(r *topic.Record) {
		if r.Status == topic.StatusDone {
			r.Status, r.ClosedAt, r.ReopenedAt, reopened = topic.StatusOpen, time.Time{}, time.Now().UTC(), true
			if leadGone {
				r.Lead = ""
			}
		}
	})
	if errors.Is(err, topic.ErrNotFound) {
		return nil, noTopic(p.ID)
	}
	if err != nil {
		return nil, topicFailed(err)
	}
	switch {
	case cur.Lead == "":
		rec.Workflow, rec.Issue = "", 0
		return m.attachLead(ctx, s, rec, req.Trace, reopenOpts)
	case !reopened:
	case resumeLead:
		params, _ := json.Marshal(ResumeParams{Name: cur.Lead})
		if _, rerr := m.audited("resume", m.resume)(ctx, serve.Request{Method: "resume", Params: params, Caller: req.Caller, Trace: req.Trace}); rerr != nil {
			return nil, rerr
		}
		m.log("", "topic.reopen", "info", fmt.Sprintf("topic %s reopened with its lead %s", p.ID, cur.Lead), req.Trace, nil)
	case leadGone:
		m.log("", "topic.reopen", "info", fmt.Sprintf("topic %s reopened; its lead %s is gone", p.ID, cur.Lead), req.Trace, nil)
	default:
		m.log("", "topic.reopen", "info", fmt.Sprintf("topic %s reopened", p.ID), req.Trace, nil)
	}
	if reopened {
		return s.Get(p.ID)
	}
	return rec, nil
}

// reopenRefusal is the refusal of a reopen that resumes a lead: who may resume it.
// It changes nothing.
func (m *Manager) reopenRefusal(c protocol.Caller) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.leadResumeRefusalLocked(c); err != nil {
		return err
	}
	return nil
}

// topicRelease is the notice that a worker of another node was killed. It closes nothing: only an explicit close does.
func (m *Manager) topicRelease(_ context.Context, req serve.Request) (any, error) {
	var p TopicParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Session == "" || strings.HasPrefix(p.Session, m.nodeName()+"/") {
		return nil, badParams(`topic.release params are {"session": "<other node>/<name>"}`)
	}
	return struct{}{}, nil
}

func (m *Manager) topicRename(_ context.Context, req serve.Request) (any, error) {
	s, p, err := m.topicByID(req, "topic.rename", true)
	if err != nil {
		return nil, err
	}
	rec, err := s.Update(p.ID, func(r *topic.Record) { r.Title = topic.CleanTitle(p.Title) })
	if errors.Is(err, topic.ErrNotFound) {
		return nil, noTopic(p.ID)
	}
	if err != nil {
		return nil, topicFailed(err)
	}
	return rec, nil
}
