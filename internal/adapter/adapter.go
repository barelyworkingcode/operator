// Package adapter hides each tool's headless protocol behind one interface (DESIGN section 12).
package adapter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/testllm"
)

// Launch is what an adapter needs to build a harness command.
type Launch struct {
	Path, Dir, SessionID string
	Conversation         string          // the tool's own conversation id; empty for a fresh start
	Env                  []string        // the node's environment; the adapter filters it
	Resume               bool            // continue the conversation SessionID names, in place of starting it
	TokenFD              int             // 3 when a secret is delivered on descriptor 3, else 0
	ConfigDir            string          // session folder holding configuration files
	ConfigEnv            []string        // plain configuration values, added after the adapter filter
	SecretEnv            []string        // "VAR=value", added after the adapter's filter
	Instructions         string          // text the harness appends to its system prompt; a worker gets a short brief: refused calls, and how to reach the chief, a terminal tool none
	Args                 []string        // the tool record's extra arguments: after the adapter's own, before Model
	Model                string          // the model the session was asked to run; empty leaves the tool's default
	Terminal             bool            // the tool's terminal UI on the conversation SessionID names, in place of the headless harness
	LLM                  *testllm.Config // OP_TEST_LLM: a lab run's local model, applied after the adapter's own filter; nil leaves the tool alone
	SessionDir           string          // the session's own folder; pi writes its lab models.json under it
}

// UsesLocalModel reports whether the named adapter honors Launch.LLM. Codex does not, so it keeps its own login.
func UsesLocalModel(name string) bool { return name == claudeName || name == piName }

type Kind string

const (
	KindTurnEnd Kind = "turn_end"
	KindText    Kind = "text"
	KindOther   Kind = "other"
)

// Usage is the token counts of one turn.
type Usage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
}

// Context is how full the model's window was after the last call of a turn. Used 0 means the
// harness gave none.
type Context struct {
	Used    int            // prompt tokens of the last call: input + cache read + cache create
	Window  int            // the window, when the harness gives one window for the session; 0 otherwise
	Windows map[string]int // window per model name, when the harness gives one per model (claude)
}

// Cache is what the last call of a turn did to the prompt cache. The zero value means the harness gave none.
type Cache struct {
	Touched bool   // the last call read or wrote cached tokens
	Tier    string // "5m" or "1h" when that call wrote tokens and the harness split them by tier; else ""
}

// ToolCall is one tool_use block: its id and the line peek renders for it.
type ToolCall struct {
	ID   string
	Line string // "Name: first line of the input", cut to 120 runes
}

// Record is what one line of the harness's output means to op.
type Record struct {
	Kind         Kind
	Lines        []string    // rendered lines for peek, watch and last_line; empty for KindOther
	ToolLines    []int       // indexes into Lines that are tool-call lines; peek --no-tools drops them
	Reply        string      // KindTurnEnd: the turn's reply
	IsError      bool        // KindTurnEnd: the harness reports the turn failed
	Interrupted  bool        // KindTurnEnd: the harness ended the turn because it was interrupted; IsError is false
	Conversation string      // the tool reports the id of its conversation
	Assistant    bool        // the harness itself produced it, as opposed to a replayed message
	TurnActive   bool        // the harness is actively working on a turn before assistant output arrives
	Input        string      // a replayed message: its text as written to stdin; empty on any other line
	Usage        Usage       // KindTurnEnd: the turn's token counts; zero when the harness gave none or op cannot read them
	Context      Context     // KindTurnEnd: the fill after the turn's last call; zero when the harness gave none or op cannot read it
	Cache        Cache       // KindTurnEnd: what the turn's last call did to the prompt cache; zero when the harness gave none
	ToolStarts   []ToolCall  // the tool_use blocks of an assistant line, whatever its Kind
	ToolEnds     []string    // the tool_use_id of each tool_result block of a user line, whatever its Kind
	Heartbeat    bool        // a running tool call reporting it is alive; not output while a call is open
	Model        string      // the line names the model; empty otherwise
	Effort       string      // the level the harness reports; empty for a report that names none
	Init         *InitInfo   // non-nil on the line that opens a conversation in the harness
	UnknownModel string      // the harness reports the requested model does not exist or is not allowed: its name
	RateLimit    []RateLimit // a rate-limit report: the five_hour and seven_day windows it carries; nil on any other line
	Assets       []Asset     // what the line names or holds, in the order Entries gives them; peek and watch mark them
}

// RateLimit is one quota window a harness reports.
type RateLimit struct {
	Window   string  // five_hour | seven_day
	Used     float64 // percent
	ResetsAt int64   // unix seconds
}

// Asset is something an entry shows beside its text. The adapter reads it from the line; the
// session decides whether the file or the bytes may be served.
type Asset struct {
	Origin string // "block" | "write" | "markdown"
	Name   string // block: "image-<n>"; else the last element of Path, uncleaned
	Block  int    // block: 1-based ordinal among the line's image blocks; else 0
	Bytes  int    // block: the size the base64 length implies; else 0
	Path   string // write, markdown: as written, percent-decoded once, scheme-free, at most 512 bytes
}

// BlockReader is an adapter that can hand over the image blocks of a line.
type BlockReader interface {
	// BlockData is the n-th image block of the line, decoded. ok is false when n is out of range or the base64 is damaged.
	BlockData(line []byte, n int) ([]byte, bool)
}

// Entry is one item of a session's conversation. From and Role are set by the session from the
// node's wrapper, never by an adapter.
type Entry struct {
	Kind string `json:"kind"`           // user | assistant | tool | result | marker | asset | skill
	Text string `json:"text"`           // markdown for assistant; the rendered tool line for tool; the body alone for user
	Tool string `json:"tool,omitempty"` // tool name, for kind tool; the skill name, for kind skill
	From string `json:"from,omitempty"` // user entries: the wrapper's from, or "terminal"
	Role string `json:"role,omitempty"` // user entries: operator | chief | worker

	ID       string `json:"id,omitempty"`       // a tool entry: the harness's call id
	Parent   string `json:"parent,omitempty"`   // an entry made inside a subagent: the call id of its Task/Agent call
	Subagent string `json:"subagent,omitempty"` // subagent type on a parent Agent/Task tool entry (e.g. "Explore", fallback tool name)

	Assets []Asset `json:"-"` // files and image blocks the entry names or holds; kind "asset" holds the line's blocks
}

// Transcriber is an adapter that turns a line of the harness's output into conversation entries.
// A user entry carries the message's raw text, wrapper included. Entries keeps no state that
// Parse reads, so a fresh instance can read out.jsonl from the start.
type Transcriber interface{ Entries(line []byte) []Entry }

// StreamingTranscriber is a Transcriber that buffers partial assistant text across lines
// before a committed Entry is emitted.
type StreamingTranscriber interface {
	Transcriber
	// PendingText returns non-whitespace assistant text still buffered after the last line
	// passed to Entries, or "" when nothing is buffered.
	PendingText() string
}

// SubagentTracker reports which subagent tool_use IDs are currently running from out.jsonl.
// active is true while the session is busy or stalled; ended is true once exited or dead.
type SubagentTracker interface{ NewSubagentTrack() SubagentTrack }

// SubagentTrack takes the journal's lines in order, each valid only during Add, and then says what is running.
type SubagentTrack interface {
	Add(line []byte)
	Running(active, ended bool) map[string]bool
}

// CallDetail is the full input and result of one tool call.
type CallDetail struct {
	Input   string // the command when the input has one, else the input as indented JSON
	Output  string // the result's text, images left out; "" while pending
	Failed  bool   // the harness marks the call failed
	Pending bool   // no result line yet
}

// CallReader is an adapter that can read one tool call in full. lines are out.jsonl lines in order.
type CallReader interface {
	Call(lines [][]byte, id string) (CallDetail, bool)
}

type Adapter interface {
	Name() string
	// Caps is what the harness can do; callers read its fields instead of probing the adapter.
	Caps() Capabilities
	// Command returns the harness's argv (argv[0] is l.Path) and its environment.
	Command(l Launch) (argv, env []string)
	// Message returns one stdin line, newline included.
	Message(text string) []byte
	// Parse never fails: a line it does not know is KindOther.
	Parse(line []byte) Record
}

// UserEchoer is an adapter whose harness does not echo the user's message on stdout, so the node
// writes it into out.jsonl itself for Entries to read.
type UserEchoer interface {
	// EchoUser returns the out.jsonl line, newline included, that records the message as delivered: the wrapped text, or a raw slash line as typed.
	EchoUser(wrapped string) []byte
}

// PromptReply is the harness's answer to one raw prompt: Handled when it consumed the line without starting a turn.
type PromptReply struct {
	Handled bool
	Error   string
}

// ReplyMessager is an adapter whose harness answers a prompt with a response that may end no turn.
type ReplyMessager interface {
	// MessageWithReply is Message plus a buffered channel that receives the matching response once.
	MessageWithReply(text string) ([]byte, <-chan PromptReply)
}

// SideReply is the answer of one fork: Text, or Error when the harness refused the fork or its prompt.
// Echo is the out.jsonl line, newline included, that records the question and the answer.
type SideReply struct {
	Text, Error string
	Echo        []byte
}

// Forker is an adapter whose harness forks its conversation and runs a prompt on the fork beside
// the running turn. Fork, Side and Parse may run on different goroutines.
type Forker interface {
	// Fork returns the stdin line that forks the conversation for the question text, already wrapped,
	// and a buffered channel that receives the fork's reply once.
	Fork(text string) ([]byte, <-chan SideReply)
	// Side reports whether a harness output line belongs to a fork. Such a line is not the conversation's:
	// the node neither journals nor parses it, and writes out (nil for none) to stdin.
	Side(line []byte) (out []byte, ok bool)
}

// Interrupter is an adapter whose harness takes a request to end the turn it runs. Interrupt and
// Parse may run on two goroutines.
type Interrupter interface {
	// Interrupt returns the stdin lines, newline included, that ask the harness to end its running turn.
	// nil means the adapter cannot name a turn yet (codex before turn/started).
	Interrupt() [][]byte
}

// Opener is an adapter whose harness needs lines on stdin before the first message.
type Opener interface {
	// Open returns the lines, newline included, the runner writes right after the harness starts.
	Open(l Launch) [][]byte
}

// ModelProber is an adapter whose harness omits the default model from its stream
// when none was passed on launch, and can be asked out-of-band without spending tokens.
type ModelProber interface {
	ProbeModel(ctx context.Context, l Launch) string
}

// ModelWindower is an adapter that knows its models' context windows when the harness reports none.
type ModelWindower interface {
	ModelWindow(model string) int // tokens; 0 when the model is unknown
}

// ConversationKeeper is an adapter whose harness writes a conversation file before any message,
// as claude does for the new conversation /clear starts. The harness refuses to start a new
// conversation under an id whose file exists.
type ConversationKeeper interface {
	// HasConversation reports whether the harness already holds a conversation under id.
	HasConversation(env []string, id string) bool
}

// TerminalLogger is an adapter whose tool, run in its terminal, keeps its conversation in a log the
// node can read. The node copies the turns the terminal added into out.jsonl when the terminal ends.
type TerminalLogger interface {
	// TerminalLog is the log of conversation id under the home env gives; "" when id is "" or there is none.
	// With id "*" it is the glob the node adopts a new-session terminal's conversation from: "" for a tool
	// whose conversation the node names at launch.
	TerminalLog(env []string, conversation string) string
	// TerminalLines returns the out.jsonl lines (no newline), oldest first, for the turns in log whose
	// step index is above after, and the highest step index in log (after when log has none). A log
	// whose lines carry no step index numbers them as lineLog does.
	TerminalLines(log []byte, after int) (lines [][]byte, last int)
}

// lineLog is TerminalLines for a log of one entry per line: the step index of a line is its ordinal
// among the non-empty lines, from 0. conv gives the out.jsonl line of an entry, or nil for none.
func lineLog(log []byte, after int, conv func(line []byte) []byte) ([][]byte, int) {
	var out [][]byte
	last, n := after, -1
	for _, line := range bytes.Split(log, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		n++
		last = max(last, n)
		if n <= after {
			continue
		}
		if b := conv(line); b != nil {
			out = append(out, bytes.TrimRight(b, "\n"))
		}
	}
	return out, last
}

// firstGlob is the first path pattern matches, or "".
func firstGlob(pattern string) string {
	m, _ := filepath.Glob(pattern)
	if len(m) == 0 {
		return ""
	}
	return m[0]
}

// InitInfo is what an init line reports: the id of the conversation the harness runs and the
// commands it accepts.
type InitInfo struct {
	SessionID string
	Commands  []string
}

// SlashCommand is one command a session accepts. Args is none, optional or required; Arg names
// the placeholder in a usage line.
type SlashCommand struct {
	Name    string `json:"name"` // no leading slash
	Args    string `json:"args"`
	Arg     string `json:"arg,omitempty"`
	Summary string `json:"summary"`
	Source  string `json:"source,omitempty"` // "op" for op's own rows; empty is the session's tool
}

// Usage is the command as a person types it: /compact [instructions].
func (c SlashCommand) Usage() string {
	switch c.Args {
	case "optional":
		return "/" + c.Name + " [" + c.Arg + "]"
	case "required":
		return "/" + c.Name + " <" + c.Arg + ">"
	}
	return "/" + c.Name
}

// Slasher is an adapter with slash commands. Terminal does not implement it.
type Slasher interface{ SlashCommands() []SlashCommand }

// EffortUnknown is the effort of a session whose level nothing tells.
const EffortUnknown = "unknown"

// Capabilities is what an adapter's harness can do beyond the base protocol. The zero value is an
// adapter with none of it.
type Capabilities struct {
	TerminalOnly        bool     // no headless protocol: the tool runs on a pty from its start
	RawSlash            bool     // the headless input takes a line starting with / as the tool's own command, unwrapped
	SequentialTurns     bool     // the harness processes one stdin message per turn; mid-turn sends queue in inbox/ until turn end
	ReplaysInput        bool     // the harness replays each message on stdout when it takes it, mid-turn or as a later turn
	ReportsConversation bool     // the harness reports its conversation id, so op never has to guess whether one exists
	ReportsCache        bool     // the harness reports a cache tier
	ClearByRestart      bool     // /clear is op's: the node starts the harness again on a new conversation, since its headless input refuses /clear
	EffortLevels        []string // the fixed levels /effort takes; nil when it takes none
	// LaunchEffort is the effort the launch args ask for, the last one when they repeat; empty when they
	// carry none. Nil when the adapter reads no effort from args.
	LaunchEffort func(args []string) string
	// SlashRefusal, with RawSlash, is the hint for a slash command the headless input cannot take; "" when it can.
	SlashRefusal      func(word string) string
	OmitUnknownEffort bool // when true, effortOf returns "" instead of EffortUnknown when neither the harness nor launch args set an effort
	// SetEffort is set when the effort change is made by op: it sends the level with each later turn.
	SetEffort func(level string)
}

var adapters = map[string]func() Adapter{
	claudeName:   func() Adapter { return claude{st: &claudeStream{}} },
	codexName:    func() Adapter { return newCodex() },
	piName:       func() Adapter { return newPi() },
	agyName:      func() Adapter { return newAgy() },
	agyACPName:   func() Adapter { return newAgyACP() },
	terminalName: func() Adapter { return terminal{} },
}

// Lookup returns a new instance each call: an adapter may keep the state of one harness process.
func Lookup(adapter string) (Adapter, bool) {
	f, ok := adapters[adapter]
	if !ok {
		return nil, false
	}
	return f(), true
}

type SlotForm string

const (
	SlotEnv  SlotForm = "env"
	SlotFile SlotForm = "file"
)

// Slot is one credential a harness takes. Name is the secret's name in the chief's store.
type Slot struct {
	Name        string
	Form        SlotForm
	Env         string      // SlotEnv: the variable
	Path        string      // SlotFile: relative to the harness home, no "..", not absolute
	Mode        os.FileMode // SlotFile
	Refreshable bool
}

// Credentialed is an adapter whose harness takes credentials. Terminal does not implement it.
type Credentialed interface {
	Slots() []Slot
	// Home is the harness home a SlotFile path is relative to, from the session's env.
	Home(env []string) string
}

// SlotsOf is nil for an unknown adapter or one that declares none.
func SlotsOf(adapterName string) []Slot {
	a, ok := Lookup(adapterName)
	if !ok {
		return nil
	}
	if c, ok := a.(Credentialed); ok {
		return c.Slots()
	}
	return nil
}

// envValue is the last value of key in env, and whether it is set.
func envValue(env []string, key string) (string, bool) {
	v, ok := "", false
	for _, kv := range env {
		if k, val, found := strings.Cut(kv, "="); found && k == key {
			v, ok = val, true
		}
	}
	return v, ok
}

// joinEnv builds a fresh slice combining base with extra slices.
func joinEnv(base []string, extra ...[]string) []string {
	n := len(base)
	for _, s := range extra {
		n += len(s)
	}
	out := make([]string, 0, n)
	out = append(out, base...)
	for _, s := range extra {
		out = append(out, s...)
	}
	return out
}

// dropEnv removes the variables whose name starts with prefix, except keep.
func dropEnv(env []string, prefix, keep string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(key, prefix) && key != keep {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// homeOf is <HOME>/<dir> from the session's env, else from the node's own home.
func homeOf(env []string, dir string) string {
	home, _ := envValue(env, "HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, dir)
}

// Names lists the registered adapters.
func Names() []string {
	names := make([]string, 0, len(adapters))
	for n := range adapters {
		names = append(names, n)
	}
	return names
}

// splitLines is one line per line of text, prefix on each.
func splitLines(text, prefix string) []string {
	var out []string
	for _, ln := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		out = append(out, prefix+ln)
	}
	return out
}
