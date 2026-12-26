package protocol

import (
	"strings"
	"time"

	"barelyworkingcode/operator/internal/adapter"
)

// The types below cross the socket or sit in a session folder; the packages that read them
// import protocol, not session.

type State string

const (
	Starting     State = "starting"
	Idle         State = "idle"
	Busy         State = "busy"
	Exited       State = "exited"
	Dead         State = "dead"
	NeedsYou     State = "needs-you"
	Stalled      State = "stalled"
	Attached     State = "attached"
	StateRunning State = "running" // named so: Running is the interface of a running harness; a terminal session whose tool runs on its pty; never idle or busy
)

// Ended is true for a state a session does not leave.
func (s State) Ended() bool { return s == Exited || s == Dead }

const (
	EventState   = "state"
	EventMessage = "message"
	EventTurn    = "turn"
	EventSwitch  = "switch"
	EventViewer  = "viewer"

	EventNote     = "note"
	EventRename   = "rename"
	EventQuestion = "question"
	EventAnswer   = "answer"
	EventCancel   = "cancel"
)

type ConfigFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type Meta struct {
	ConfigFiles []ConfigFile `json:"config_files,omitempty"`
	Config      string       `json:"config,omitempty"`
	Env         []string     `json:"env,omitempty"`
	Name        string       `json:"name"`
	GUID        string       `json:"guid,omitempty"` // the identity of this session; a killed session's name reused gets a new one
	Tool        string       `json:"tool"`
	Adapter     string       `json:"adapter"`
	Path        string       `json:"path"`
	Dir         string       `json:"dir"`
	SessionID   string       `json:"session_id"`
	Argv        []string     `json:"argv"`
	CreatedAt   time.Time    `json:"created_at"`
	OpVersion   string       `json:"op_version"`
	Role        string       `json:"role,omitempty"`
	Args        []string     `json:"args,omitempty"`  // the tool record's launch arguments at start; resume and attach use them again
	Model       string       `json:"model,omitempty"` // the model the start asked for; Status.Model is the one the harness reports
	Project     string       `json:"project,omitempty"`

	ProjectStart bool   `json:"project_start,omitempty"` // the node resolved Project through project.start
	MCPProject   string `json:"mcp_project,omitempty"`   // the project whose MCP grants a start delivered; the bridge serves them

	Conversation         string `json:"conversation,omitempty"`          // the tool's own conversation id, once it reports one
	PreviousConversation string `json:"previous_conversation,omitempty"` // the conversation a command such as /clear left
	ConversationEmpty    bool   `json:"conversation_empty,omitempty"`    // Conversation was started by a command and holds no message; the tool has nothing to resume

	Stall *StallLimits `json:"stall,omitempty"` // set only when the start gave --stall

	IdleNotice     *time.Duration `json:"idle_notice,omitempty"` // set only when the start gave --idle
	Waiting        *Waiting       `json:"waiting,omitempty"`     // what op waiting declared; stale once a later turn ends
	Noticed        Noticed        `json:"noticed,omitzero"`
	Reported       string         `json:"reported,omitempty"` // DONE or PARKED, from the last op send chief that began with it
	TopicReplyNode string         `json:"topic_reply_node,omitempty"`
	Lead           string         `json:"lead,omitempty"`
	Topic          string         `json:"topic,omitempty"`      // the worker's one current topic; only the node writes it, never a caller
	LastTopic      string         `json:"last_topic,omitempty"` // the latest topic it was bound to; kept after unbind so the audit still finds it
	LeadOf         string         `json:"lead_of,omitempty"`    // the topic this chief leads; only the node writes it, at the start the node makes for a lead
	// StartedBy is "<node>/<session>" of the verified chief that started this terminal session; "" otherwise.
	// Only the node writes it, at start, never from StartParams. A session with it rates as the chief.
	StartedBy string `json:"started_by,omitempty"`
	// ReportedReceived is Status.Received when Reported was set; a later message makes the mark stale.
	ReportedReceived int `json:"reported_received,omitempty"`
}

// Waiting is a declared wait: the session's idle notices are held until Until. Turns is
// Status.Turns when it was declared.
type Waiting struct {
	Until time.Time `json:"until"`
	What  string    `json:"what"`
	Turns int       `json:"turns"`
	Since time.Time `json:"since,omitzero"` // when it was declared
}

// Noticed holds, per notice, the idle start of the stretch it was sent for.
type Noticed struct {
	IdleAt     time.Time `json:"idle_at,omitzero"`
	CacheAt    time.Time `json:"cache_at,omitzero"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
}

// CacheState is the clock of the prompt cache. It is an estimate: At is when the node read the
// result line, which is after the last call began.
type CacheState struct {
	Tier    string    `json:"tier,omitempty"` // "5m" or "1h"; empty until a call that wrote reports it
	At      time.Time `json:"at"`             // when the node read the result line of the last turn that touched the cache
	ReadPct float64   `json:"read_pct"`       // that turn's cache-read share of its usage; 0 when the sum is 0
}

type Status struct {
	State         State      `json:"state"`
	Reason        string     `json:"reason"`
	Since         time.Time  `json:"since"`
	Title         string     `json:"title"`
	Note          string     `json:"note,omitempty"`
	LastLine      string     `json:"last_line"`
	LastMessageAt *time.Time `json:"last_message_at,omitempty"` // the last line the harness produced; nil until the first
	PID           int        `json:"pid"`
	PGID          int        `json:"pgid"`
	StartedAt     *time.Time `json:"started_at"`
	ProcStart     string     `json:"proc_start"`
	Cmdline       string     `json:"cmdline"`
	ExitCode      *int       `json:"exit_code"`
	Turns         int        `json:"turns"`
	Received      int        `json:"received"`
	Unanswered    int        `json:"unanswered"`
	Seq           int        `json:"seq"`
	TerminalRan   bool       `json:"terminal,omitempty"`
	Model         string     `json:"model,omitempty"`  // the last model the harness reported
	Effort        string     `json:"effort,omitempty"` // the last effort the harness reported since the process started

	SlashCommands []string `json:"slash_commands,omitempty"` // the commands the last init line reported

	Context *ContextFill `json:"context,omitempty"` // the fill after the last turn that reported one

	Cache *CacheState `json:"cache,omitempty"` // the last turn that read or wrote cached tokens

	ColdClearAt *time.Time `json:"cold_clear_at,omitempty"` // the last cold restart's clear

	ToolCall     string `json:"tool_call,omitempty"`      // stalled only
	StallLimitMS int64  `json:"stall_limit_ms,omitempty"` // stalled only

	OpenCall string `json:"open_call,omitempty"` // the newest tool call the harness has started and not ended, "Name: first line"; busy and stalled only

	CancelAt *time.Time `json:"cancel_at,omitempty"` // when a cancel was asked for, set only once the tool has not ended the turn CancelWait later
}

// Event is one events.jsonl line. It never holds a message body or a reply.
type Event struct {
	Seq       int            `json:"seq"`
	Time      time.Time      `json:"time"`
	Kind      string         `json:"kind"`
	State     State          `json:"state,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	MessageID string         `json:"message_id,omitempty"`
	From      *Caller        `json:"from,omitempty"`
	Trace     string         `json:"trace,omitempty"`
	Turn      int            `json:"turn,omitempty"`
	Mode      string         `json:"mode,omitempty"`    // EventSwitch only
	Viewers   *int           `json:"viewers,omitempty"` // EventViewer only: the count after it
	ExitCode  *int           `json:"exit_code,omitempty"`
	Usage     *adapter.Usage `json:"usage,omitempty"`

	Note           string `json:"note,omitempty"`           // EventNote only
	Title          string `json:"title,omitempty"`          // EventRename only
	Role           string `json:"role,omitempty"`           // EventRename and EventCancel: the caller's role
	QuestionID     string `json:"question_id,omitempty"`    // question, answer, and a needs-you state
	Question       string `json:"question,omitempty"`       // EventQuestion only
	Recommendation string `json:"recommendation,omitempty"` // EventQuestion only
	Outcome        string `json:"outcome,omitempty"`        // EventAnswer only

	ToolCall string `json:"tool_call,omitempty"` // a stalled state only
	LimitMS  int64  `json:"limit_ms,omitempty"`  // a stalled state only

	By string `json:"by,omitempty"` // EventCancel only: the chief session that asked, else empty
}

// StallLimits is what --stall recorded in meta.json, in milliseconds.
type StallLimits struct {
	ToolRunningMS int64 `json:"tool_running_ms"`
	NoOutputMS    int64 `json:"no_output_ms"`
}

// ContextFill is the fill of the model's window after the last turn that reported one. It is a
// gauge kept in state.json; the totals that sum every turn stay in events.jsonl.
type ContextFill struct {
	Used   int    `json:"used"`
	Window int    `json:"window"`          // 0: the tool reports none
	Model  string `json:"model,omitempty"` // the session's model when the turn ended
}

type EventsParams struct {
	Since  *int `json:"since,omitempty"`
	Follow bool `json:"follow"`
}

type EventsResult struct {
	LastSeq int `json:"last_seq"`
}

// SlashVerb is the verb a slash command names: padding and one leading "/" removed. Authz rates a
// slash call and the node runs it by this one function, so the verb rated is the verb run.
func SlashVerb(command string) string {
	return strings.TrimPrefix(strings.TrimSpace(command), "/")
}
