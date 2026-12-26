package session

import (
	"context"
	"encoding/json"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

type PsRow struct {
	Config        string     `json:"config,omitempty"`
	Name          string     `json:"name"`
	GUID          string     `json:"guid"`
	Tool          string     `json:"tool"`
	State         State      `json:"state"`
	Reason        string     `json:"reason"`
	Since         time.Time  `json:"since"`
	Title         string     `json:"title"`
	LastLine      string     `json:"last_line"`
	LastMessageAt *time.Time `json:"last_message_at,omitempty"` // non-terminal sessions only; absent until the first line
	Dir           string     `json:"dir"`
	Turns         int        `json:"turns"`
	Unanswered    int        `json:"unanswered"`
	Note          string     `json:"note"`
	Role          string     `json:"role"`
	Model         string     `json:"model,omitempty"`
	Effort        string     `json:"effort,omitempty"`   // every row of a non-terminal session whose adapter reads one; "unknown" when nothing tells, or omitted when OmitUnknownEffort
	Terminal      bool       `json:"terminal,omitempty"` // a terminal session
	Project       string     `json:"project,omitempty"`  // the project that started the session, by project.start or a bound start
	Topic         *string    `json:"topic,omitempty"`    // nil with the setting off; with it on every row carries it, "" when unbound
	LeadOf        string     `json:"lead_of,omitempty"`  // a chief that leads a topic: the topic's id; the page never takes it for the chief

	IdleNotice *time.Duration `json:"idle_notice,omitempty"` // the --idle time, only when given
	Reported   string         `json:"reported,omitempty"`    // DONE or PARKED, while current

	Agent         string `json:"agent,omitempty"`          // the agent the session started with
	AgentRevision string `json:"agent_revision,omitempty"` // its revision, 64 hex

	Launch *LaunchBrief `json:"launch,omitempty"` // with --launch: the launch line and the head of the appended prompt

	PendingQuestions int             `json:"pending_questions"`
	LatestQuestion   *QuestionBrief  `json:"latest_question,omitempty"`
	Questions        []QuestionBrief `json:"questions,omitempty"` // every pending question, oldest first

	Stall *StallBrief `json:"stall,omitempty"`

	OpenCall string       `json:"open_call,omitempty"` // the newest open tool call, "Name: first line"; busy and stalled only
	Cancel   *CancelBrief `json:"cancel,omitempty"`    // a cancel the tool has not answered CancelWait after the request

	Context *ContextBrief `json:"context,omitempty"` // every row of a non-terminal session, zero value included

	Cache *CacheBrief `json:"cache,omitempty"` // every row of a non-terminal session whose adapter reports a cache, zero value included

	CanCancel bool `json:"can_cancel"` // a non-terminal session whose adapter can interrupt a turn; an older node has no key

	ColdDueAt *time.Time `json:"cold_due_at,omitempty"` // a cold-restart chief with a known due time only

	Waiting *WaitingBrief `json:"waiting,omitempty"` // a declared wait no later turn or clear has ended; it stays once overdue
	Run     *RunBrief     `json:"run,omitempty"`     // work under the session outside its turn, running or ended

	Viewers       int        `json:"viewers"`
	ViewersLeftAt *time.Time `json:"viewers_left_at,omitempty"` // attached with no viewer only
}

// RunBrief is a process that runs, or ran, under an idle agent session or a terminal session.
type RunBrief struct {
	Command string     `json:"command"` // redacted; "" when it could not be read
	Since   time.Time  `json:"since"`
	EndedAt *time.Time `json:"ended_at,omitempty"`
}

// LaunchBrief is the session's launch line for --launch: the harness command with the appended
// prompt replaced by its size, and the head of the prompt.
type LaunchBrief struct {
	Argv        []string `json:"argv"`
	PromptHead  string   `json:"prompt_head"`
	PromptBytes int      `json:"prompt_bytes"`
}

// PsParams is the params of ps; launch asks for the launch line of every row.
type PsParams struct {
	Launch bool `json:"launch,omitempty"`
}

type QuestionBrief struct {
	ID             string    `json:"id"`
	Question       string    `json:"question"`
	Recommendation string    `json:"recommendation,omitempty"`
	To             string    `json:"to,omitempty"`
	AskedAt        time.Time `json:"asked_at"`
}

// StallBrief is why a session is stalled; ps and wait carry it only while the state is stalled.
type StallBrief struct {
	Reason   string    `json:"reason"`
	ToolCall string    `json:"tool_call,omitempty"`
	LimitMS  int64     `json:"limit_ms"`
	Since    time.Time `json:"since"`
}

func stallOf(st Status) *StallBrief {
	if st.State != Stalled {
		return nil
	}
	return &StallBrief{Reason: st.Reason, ToolCall: st.ToolCall, LimitMS: st.StallLimitMS, Since: st.Since}
}

// CancelBrief says a cancel was asked for and the turn is still open. Settled is always false: the
// field is gone when the turn ends.
type CancelBrief struct {
	At      time.Time `json:"at"`
	Settled bool      `json:"settled"`
}

type PsResult struct {
	Sessions []PsRow  `json:"sessions"`
	Held     []string `json:"held"` // names of the secrets the node holds; a node older than this release sends none
}

func (m *Manager) ps(_ context.Context, req serve.Request) (any, error) {
	var p PsParams
	_ = json.Unmarshal(req.Params, &p)
	// A tailnet caller never gets the launch line: the prompt head is owner-written text.
	launch := p.Launch && req.Caller.Carrier != protocol.CarrierTailnet
	recs, err := m.List()
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "check the permissions of " + m.root}
	}
	rows := make([]PsRow, 0, len(recs))
	for _, rec := range recs {
		st, meta := rec.Status(), rec.Meta()
		if req.Caller.Role == protocol.RoleWorker && (req.Caller.Carrier == protocol.CarrierTailnet || req.Caller.Node == protocol.NodeUnknown || meta.Name != req.Caller.Session) {
			continue // a worker sees only its own row; a worker of a peer node, or a session name this node does not hold, sees none
		}
		row := PsRow{
			Name: meta.Name, GUID: meta.GUID, Tool: meta.Tool, Config: meta.Config, State: st.State, Reason: st.Reason, Since: st.Since,
			Title: st.Title, LastLine: st.LastLine, Dir: meta.Dir, Turns: st.Turns, Unanswered: st.Unanswered, Note: st.Note,
			Role: displayRole(meta), Model: st.Model, Project: meta.Project, LeadOf: meta.LeadOf,
		}
		row.IdleNotice = meta.IdleNotice
		row.Reported = reportedMark(meta, st)
		if ar, ok := agentRecordOf(rec.Dir()); ok {
			row.Agent, row.AgentRevision = ar.Name, ar.Revision
		}
		if launch {
			row.Launch = launchBriefOf(rec, m.logger)
		}
		t := meta.Topic
		row.Topic = &t
		row.Stall = stallOf(st)
		if st.State == Busy || st.State == Stalled {
			row.OpenCall = st.OpenCall
			if st.CancelAt != nil {
				row.Cancel = &CancelBrief{At: *st.CancelAt}
			}
		}
		row.Waiting = waitingOf(meta, st)
		row.Run = m.runOf(rec, st)
		if !isTerminalSession(rec) {
			row.LastMessageAt = st.LastMessageAt
			row.Effort = effortOf(st, meta)
			b := briefOf(st.Context)
			row.Context = &b
			if a, ok := adapter.Lookup(meta.Adapter); ok {
				_, row.CanCancel = a.(adapter.Interrupter)
			}
			if reportsCache(meta.Adapter) {
				cb := briefOfCache(st.Cache)
				row.Cache = &cb
				if due, ok := coldDueAt(st); ok && coldScope(rec, m.logger) {
					row.ColdDueAt = &due
				}
			}
		}
		if pending := rec.Pending(); len(pending) > 0 {
			q := pending[len(pending)-1]
			row.PendingQuestions = len(pending)
			row.LatestQuestion = &QuestionBrief{ID: q.ID, Question: q.Question, Recommendation: q.Recommendation, To: q.To, AskedAt: q.AskedAt}
			for _, p := range pending {
				row.Questions = append(row.Questions, QuestionBrief{ID: p.ID, Question: p.Question, Recommendation: p.Recommendation, To: p.To, AskedAt: p.AskedAt})
			}
		}
		switch {
		case isTerminalSession(rec):
			row.Terminal = true
			if st.State == StateRunning || st.State == NeedsYou {
				row.Viewers, row.LastLine = m.terminalOf(meta.Name)
			}
		case st.State == Attached:
			row.Viewers, row.ViewersLeftAt = m.viewersOf(meta.Name)
		}
		rows = append(rows, row)
	}
	return PsResult{Sessions: rows, Held: m.heldNames()}, nil
}

// terminalNamed is the terminal of a live session, nil when it has none.
func (m *Manager) terminalNamed(name string) Terminal {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[name]
	if !ok {
		return nil
	}
	tp, _ := e.run.(Terminal)
	return tp
}

// viewersOf reads the viewers of an attached session's terminal; a session with no terminal has none.
func (m *Manager) viewersOf(name string) (int, *time.Time) {
	tp := m.terminalNamed(name)
	if tp == nil {
		return 0, nil
	}
	n := tp.Viewers().Count()
	if n > 0 {
		return n, nil
	}
	left := tp.Viewers().LeftAt()
	return 0, &left
}

// terminalOf reads a live terminal session: its viewers, and the last line of its screen as plain text.
// The line is worked out here and never written to state.json.
func (m *Manager) terminalOf(name string) (int, string) {
	tp := m.terminalNamed(name)
	if tp == nil {
		return 0, ""
	}
	return tp.Viewers().Count(), cut(plainLinks(lastLine(screenLines(tp.Viewers().Tail()))), lastLineRunes)
}

// effortOf is the effort a row shows: what the harness reported, else what the launch arguments
// ask for, else "" (OmitUnknownEffort) or unknown. No settings file is read. An adapter that reads none gives "".
func effortOf(st Status, meta Meta) string {
	a, ok := adapter.Lookup(meta.Adapter)
	if !ok {
		return ""
	}
	caps := a.Caps()
	if caps.LaunchEffort == nil {
		return ""
	}
	level := st.Effort
	if level == "" {
		level = caps.LaunchEffort(meta.Args)
	}
	if !validEffort(level) {
		if caps.OmitUnknownEffort {
			return ""
		}
		return adapter.EffortUnknown
	}
	return level
}

// validEffort accepts 1 to 16 characters of a-z, 0-9 and "-".
func validEffort(s string) bool {
	if s == "" || len(s) > 16 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
