package adapter

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/buildinfo"
)

const agyACPName = "agy-acp"

var agyACPEffortLevels = []string{"low", "medium", "high", "xhigh"}

// agyACP speaks `agy acp --stdio`, JSON-RPC 2.0 (PROTOCOL.md, agy-acp). One instance serves one process.
// A session/prompt sent while another runs supersedes it: agy answers the older one at once and the
// work goes on under the newer, so only the answer to the latest prompt ends the turn.
type agyACP struct {
	mu       sync.Mutex
	nextID   int
	sid      string
	resumed  string // the conversation Open resumes; a session/resume answer need not repeat it
	ready    chan struct{}
	readied  bool
	model    string // the model set_model asks for
	effort   string // the level set_config_option asks for
	sent     bool   // the first prompt carried model and effort
	active   int    // the number of the latest session/prompt id; an op_user line carries it, so a fresh reader of out.jsonl knows it
	reserved int    // the number EchoUser took for the prompt Message writes next
	usage    Usage
	used     int
	window   int
	names    map[string]string // tool call id -> name, for the open calls of the turn
	parse    agyTurnState
	cwd      string              // the folder session/new or session/resume ran in; a fork takes it too
	sideIDs  map[string]*acpFork // the id of a fork's pending request -> the fork
	sideSIDs map[string]*acpFork // a fork's session id -> the fork, until session/close is answered

	entry agyTurnState // Entries only
}

func newAgyACP() *agyACP {
	return &agyACP{ready: make(chan struct{}), names: map[string]string{}, sideIDs: map[string]*acpFork{}, sideSIDs: map[string]*acpFork{}}
}

func (*agyACP) Name() string { return agyACPName }

func (a *agyACP) Caps() Capabilities {
	return Capabilities{
		ReportsConversation: true,
		EffortLevels:        agyACPEffortLevels,
		LaunchEffort:        func(args []string) string { return lastFlagValue(args, "--effort") },
		OmitUnknownEffort:   true,
	}
}

func (*agyACP) Slots() []Slot            { return (&agy{}).Slots() }
func (*agyACP) Home(env []string) string { return (&agy{}).Home(env) }

// Command starts `agy acp`, which takes no --model or --effort: Open sends them as requests.
func (a *agyACP) Command(l Launch) (argv, env []string) {
	if l.Terminal {
		return newAgy().Command(l)
	}
	argv = []string{l.Path, "acp", "--stdio", "--dangerously-skip-permissions"}
	for i := 0; i < len(l.Args); i++ {
		switch arg := l.Args[i]; {
		case (arg == "--model" || arg == "--effort") && i+1 < len(l.Args):
			i++
		case strings.HasPrefix(arg, "--model=") || strings.HasPrefix(arg, "--effort="):
		default:
			argv = append(argv, arg)
		}
	}
	return argv, joinEnv(l.Env, l.ConfigEnv, l.SecretEnv)
}

// request encodes one line with id "<method>:<n>", so a response says what it answers; n 0 takes the next number.
func (a *agyACP) request(method string, n int, params any) []byte {
	if n == 0 {
		n = a.next()
	}
	b, _ := marshal(map[string]any{"jsonrpc": "2.0", "id": method + ":" + strconv.Itoa(n), "method": method, "params": params})
	return b
}

func (a *agyACP) next() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nextID++
	return a.nextID
}

// raise makes n the latest prompt unless a later one is known. The caller holds a.mu.
func (a *agyACP) raise(n int) { a.active = max(a.active, n) }

func (a *agyACP) Open(l Launch) [][]byte {
	session := map[string]any{"cwd": l.Dir, "mcpServers": []any{}}
	if l.Instructions != "" {
		session["_meta"] = map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": l.Instructions}}}
	}
	method := "session/new"
	if l.Conversation != "" {
		method = "session/resume"
		session["sessionId"] = l.Conversation
	}
	a.mu.Lock()
	a.resumed = l.Conversation
	a.cwd = l.Dir
	a.model = lastFlagValue(l.Args, "--model")
	if l.Model != "" {
		a.model = l.Model
	}
	a.effort = lastFlagValue(l.Args, "--effort")
	a.mu.Unlock()
	init := a.request("initialize", 0, map[string]any{"protocolVersion": 1, "clientInfo": map[string]string{"name": "op", "version": buildinfo.Version}})
	open := a.request(method, 0, session)
	return [][]byte{init, open}
}

func (a *agyACP) Message(text string) []byte {
	select {
	case <-a.ready:
	case <-time.After(handshakeWait):
	}
	a.mu.Lock()
	sid, model, effort, sent, n := a.sid, a.model, a.effort, a.sent, a.reserved
	a.sent, a.reserved = true, 0
	a.mu.Unlock()
	var out []byte
	if !sent && model != "" {
		b := a.request("session/set_model", 0, map[string]any{"sessionId": sid, "modelId": model})
		out = append(out, b...)
	}
	if !sent && effort != "" {
		b := a.request("session/set_config_option", 0, map[string]any{"sessionId": sid, "configId": "thought_level", "value": effort})
		out = append(out, b...)
	}
	if n == 0 {
		n = a.next()
	}
	a.mu.Lock()
	a.raise(n)
	a.mu.Unlock()
	b := a.request("session/prompt", n, map[string]any{"sessionId": sid, "prompt": []map[string]string{{"type": "text", "text": text}}})
	return append(out, b...)
}

// Interrupt is session/cancel, a notification; nil before the session id is known.
func (a *agyACP) Interrupt() [][]byte {
	a.mu.Lock()
	sid := a.sid
	a.mu.Unlock()
	if sid == "" {
		return nil
	}
	b, _ := marshal(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]string{"sessionId": sid}})
	return [][]byte{b}
}

func (a *agyACP) settle(sid string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if sid == "" {
		sid = a.resumed
	}
	a.sid = sid
	if !a.readied {
		a.readied = true
		close(a.ready)
	}
}

// EchoUser writes the user's message as an op_user line, as agy; ACP does not echo it. It is written before
// the prompt, and takes the number of the prompt id Message writes next.
func (a *agyACP) EchoUser(wrapped string) []byte {
	n := a.next()
	a.mu.Lock()
	a.reserved = n
	a.raise(n)
	a.mu.Unlock()
	b, _ := marshal(map[string]any{"type": "op_user", "text": wrapped, "prompt": n})
	return b
}

type acpUsage struct {
	InputTokens      int `json:"inputTokens"`
	OutputTokens     int `json:"outputTokens"`
	CachedReadTokens int `json:"cachedReadTokens"`
}

type acpUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`
	Content       struct {
		Text string `json:"text"`
	} `json:"content"`
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title"`
	Name       string          `json:"name"`
	RawInput   json.RawMessage `json:"rawInput"`
	Args       json.RawMessage `json:"args"`
	Status     string          `json:"status"`
	Used       int             `json:"used"`
	Size       int             `json:"size"`
}

type acpIn struct {
	Type   string          `json:"type"`
	Prompt int             `json:"prompt"`
	Text   string          `json:"text"`
	Answer string          `json:"answer"`
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Result struct {
		SessionID  string   `json:"sessionId"`
		StopReason string   `json:"stopReason"`
		Usage      acpUsage `json:"usage"`
		Models     struct {
			CurrentModelID string `json:"currentModelId"`
		} `json:"models"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Params struct {
		SessionID string    `json:"sessionId"`
		Update    acpUpdate `json:"update"`
	} `json:"params"`
}

// method is what a response answers: the part of its id before the colon.
func (in acpIn) method() (string, string) {
	var id string
	_ = json.Unmarshal(in.ID, &id)
	m, _, _ := strings.Cut(id, ":")
	return m, id
}

func (u acpUpdate) tool() (name string, line string) {
	name = u.Name
	if name == "" {
		name = u.Title
	}
	input := u.RawInput
	if len(input) == 0 {
		input = u.Args
	}
	return name, agyToolLine(name, input)
}

func (a *agyACP) Parse(line []byte) Record {
	var in acpIn
	if json.Unmarshal(line, &in) != nil {
		return Record{Kind: KindOther}
	}
	if in.Type == "op_user" {
		a.mu.Lock()
		a.raise(in.Prompt)
		a.mu.Unlock()
		return Record{Kind: KindText, Lines: splitLines(in.Text, "> ")}
	}
	if in.Method == "session/update" {
		return a.update(in.Params.Update)
	}
	if in.Method != "" || len(in.ID) == 0 {
		return Record{Kind: KindOther}
	}
	method, id := in.method()
	switch method {
	case "initialize":
		// A new process numbers its prompts from 1 again.
		a.mu.Lock()
		a.active = 0
		a.mu.Unlock()
	case "session/new", "session/resume":
		if in.Error != nil {
			a.settle("")
			return Record{Kind: KindText, Lines: []string{in.Error.Message}}
		}
		a.settle(in.Result.SessionID)
		a.mu.Lock()
		sid := a.sid
		a.mu.Unlock()
		return Record{Kind: KindOther, Conversation: sid, Init: &InitInfo{SessionID: sid}, Model: in.Result.Models.CurrentModelID}
	case "session/set_model":
		a.mu.Lock()
		model := a.model
		a.mu.Unlock()
		if in.Error != nil {
			return Record{Kind: KindText, Lines: []string{in.Error.Message}, UnknownModel: model}
		}
		return Record{Kind: KindOther, Model: model}
	case "session/prompt":
		return a.promptEnd(in, id)
	}
	if in.Error != nil {
		return Record{Kind: KindText, Lines: []string{in.Error.Message}}
	}
	return Record{Kind: KindOther}
}

func (a *agyACP) update(u acpUpdate) Record {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch u.SessionUpdate {
	case "agent_message_chunk":
		a.parse.buf.WriteString(u.Content.Text)
		return Record{Kind: KindOther, Assistant: true}
	case "agent_thought_chunk":
		return Record{Kind: KindOther, Assistant: true, TurnActive: true}
	case "usage_update":
		a.used, a.window = u.Used, u.Size
	case "tool_call":
		name, line := u.tool()
		a.names[u.ToolCallID] = name
		rec := Record{Kind: KindText, Assistant: true, ToolStarts: []ToolCall{{ID: u.ToolCallID, Line: line}}}
		if text, ok := a.parse.flushText(); ok {
			rec.Lines, rec.Assets = splitLines(text, ""), agyTextAssets(text)
		}
		rec.ToolLines = []int{len(rec.Lines)}
		rec.Lines = append(rec.Lines, line)
		return rec
	case "tool_call_update":
		// invoke_subagent completes at launch while the subagent runs on; its call stays open to the turn end.
		if acpToolTerminal(u.Status) && a.names[u.ToolCallID] != "invoke_subagent" {
			delete(a.names, u.ToolCallID)
			return Record{Kind: KindOther, Assistant: true, ToolEnds: []string{u.ToolCallID}}
		}
		return Record{Kind: KindOther, Assistant: true, Heartbeat: true}
	}
	return Record{Kind: KindOther}
}

func acpToolTerminal(status string) bool {
	return status == "completed" || status == "failed" || status == "cancelled"
}

// promptEnd ends the turn when it answers the latest prompt; an older one was superseded.
func (a *agyACP) promptEnd(in acpIn, id string) Record {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.usage.InputTokens += in.Result.Usage.InputTokens
	a.usage.OutputTokens += in.Result.Usage.OutputTokens
	a.usage.CacheReadInputTokens += in.Result.Usage.CachedReadTokens
	_, num, _ := strings.Cut(id, ":")
	if n, _ := strconv.Atoi(num); n != a.active {
		return Record{Kind: KindOther}
	}
	rec := Record{Kind: KindTurnEnd, Assistant: true, Usage: a.usage, Context: Context{Used: a.used, Window: a.window}}
	if text, ok := a.parse.flushText(); ok {
		rec.Lines, rec.Assets = splitLines(text, ""), agyTextAssets(text)
	}
	rec.Reply = a.parse.lastEmitted
	switch {
	case in.Error != nil:
		rec.IsError, rec.Reply = true, in.Error.Message
	case in.Result.StopReason == "cancelled":
		rec.Interrupted = true
	}
	a.usage, a.used = Usage{}, 0
	a.parse.reset()
	clear(a.names)
	return rec
}

// Entries reads op_user lines, streamed message text, one tool entry per tool call and failed prompts.
func (a *agyACP) Entries(line []byte) []Entry {
	var in acpIn
	if json.Unmarshal(line, &in) != nil {
		return nil
	}
	var out []Entry
	flush := func() {
		if e, ok := a.entry.flushEntry(); ok {
			out = append(out, e)
		}
	}
	switch {
	case in.Type == "op_user":
		flush()
		out = append(out, Entry{Kind: "user", Text: in.Text})
	case in.Type == "op_btw":
		// A side question and its answer; the primary turn's buffered text stays buffered.
		out = append(out, Entry{Kind: "user", Text: in.Text}, Entry{Kind: "assistant", Text: in.Answer})
	case in.Method == "session/update":
		u := in.Params.Update
		switch u.SessionUpdate {
		case "agent_message_chunk":
			a.entry.buf.WriteString(u.Content.Text)
		case "tool_call":
			flush()
			name, line := u.tool()
			e := Entry{Kind: "tool", Text: line, Tool: name, ID: u.ToolCallID}
			if name == "invoke_subagent" {
				e.Subagent = name
			}
			out = append(out, e)
		}
	case len(in.ID) > 0 && in.Method == "":
		if m, _ := in.method(); m == "session/prompt" {
			flush()
			if in.Error != nil {
				out = append(out, Entry{Kind: "result", Text: in.Error.Message})
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return limitAssets(out)
}

func (a *agyACP) PendingText() string { return a.entry.pendingText() }

// acpFork is one side question: session/fork, then session/prompt on the fork, then session/close.
type acpFork struct {
	text string
	sid  string
	buf  strings.Builder
	ch   chan SideReply
}

// Fork waits for the handshake as Message does, then forks the conversation for one side question.
func (a *agyACP) Fork(text string) ([]byte, <-chan SideReply) {
	select {
	case <-a.ready:
	case <-time.After(handshakeWait):
	}
	f := &acpFork{text: text, ch: make(chan SideReply, 1)}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sideRequest(f, "session/fork", map[string]any{"sessionId": a.sid, "cwd": a.cwd, "mcpServers": []any{}}), f.ch
}

// sideRequest numbers a fork's request and remembers its id. The caller holds a.mu.
func (a *agyACP) sideRequest(f *acpFork, method string, params any) []byte {
	a.nextID++
	id := method + ":" + strconv.Itoa(a.nextID)
	a.sideIDs[id] = f
	b, _ := marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return b
}

// Side takes the answers to a fork's requests and the updates of any session other than the conversation's.
func (a *agyACP) Side(line []byte) ([]byte, bool) {
	var in acpIn
	if json.Unmarshal(line, &in) != nil {
		return nil, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if in.Method == "session/update" {
		sid := in.Params.SessionID
		if sid == "" || sid == a.sid || sid == a.resumed {
			return nil, false
		}
		if f := a.sideSIDs[sid]; f != nil && in.Params.Update.SessionUpdate == "agent_message_chunk" {
			f.buf.WriteString(in.Params.Update.Content.Text)
		}
		return nil, true
	}
	if in.Method != "" || len(in.ID) == 0 {
		return nil, false
	}
	method, id := in.method()
	f := a.sideIDs[id]
	if f == nil {
		return nil, false
	}
	delete(a.sideIDs, id)
	switch method {
	case "session/fork":
		if in.Error != nil || in.Result.SessionID == "" {
			msg := "no session id in the session/fork answer"
			if in.Error != nil {
				msg = in.Error.Message
			}
			f.ch <- SideReply{Error: msg}
			return nil, true
		}
		f.sid = in.Result.SessionID
		a.sideSIDs[f.sid] = f
		return a.sideRequest(f, "session/prompt", map[string]any{"sessionId": f.sid, "prompt": []map[string]string{{"type": "text", "text": f.text}}}), true
	case "session/prompt":
		if in.Error != nil {
			f.ch <- SideReply{Error: in.Error.Message}
		} else {
			answer := f.buf.String()
			echo, _ := marshal(map[string]any{"type": "op_btw", "text": f.text, "answer": answer})
			f.ch <- SideReply{Text: answer, Echo: echo}
		}
		return a.sideRequest(f, "session/close", map[string]string{"sessionId": f.sid}), true
	case "session/close":
		delete(a.sideSIDs, f.sid)
	}
	return nil, true
}
