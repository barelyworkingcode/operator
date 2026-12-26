package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const piName = "pi-rpc"

// pi speaks pi's `--mode rpc`: JSONL commands on stdin, events on stdout (DESIGN section 12). One
// instance serves one process.
type pi struct {
	mu      sync.Mutex
	nextID  int
	window  int // the model's context window from get_state; it stays across runs
	usage   Usage
	fill    int    // input + cache read + cache write of the run's last model call
	text    string // the last assistant text of the run
	stop    string // stopReason of the run's last assistant message
	errText string // errorMessage of that message
	pending string // request id of the raw prompt awaiting its response
	reply   chan PromptReply
}

func newPi() *pi { return &pi{} }

func (*pi) Name() string { return piName }

func (*pi) Slots() []Slot {
	return []Slot{{Name: "anthropic-key", Form: SlotEnv, Env: "ANTHROPIC_API_KEY"}}
}

func (*pi) Home(env []string) string { return homeOf(env, ".pi") }

func (*pi) Command(l Launch) (argv, env []string) {
	id := l.SessionID
	if l.Resume && l.Conversation != "" {
		id = l.Conversation
	}
	argv = []string{l.Path}
	if !l.Terminal {
		argv = append(argv, "--mode", "rpc")
	}
	argv = append(argv, "--session-id", id)
	if !l.Terminal && l.Instructions != "" {
		argv = append(argv, "--append-system-prompt", l.Instructions)
	}
	argv = append(argv, l.Args...)
	if l.Model != "" && l.LLM == nil {
		argv = append(argv, "--model", l.Model)
	}
	env = joinEnv(l.Env, l.ConfigEnv, l.SecretEnv)
	if l.ConfigDir != "" {
		env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "PI_CODING_AGENT_DIR=") })
		env = append(env, "PI_CODING_AGENT_DIR="+l.ConfigDir)
	}
	if l.LLM != nil {
		argv, env = piLocal(argv, env, l)
	}
	return argv, env
}

// piLocal registers the lab endpoint as a pi provider named optest in a models.json of the session's own,
// and points pi at that folder. A write that fails leaves pi to exit on the unknown model, which the session shows.
func piLocal(argv, env []string, l Launch) ([]string, []string) {
	c := l.LLM
	dir := filepath.Join(l.SessionDir, "pi-agent")
	if l.SessionDir != "" && os.MkdirAll(dir, 0o700) == nil {
		models := map[string]any{"providers": map[string]any{piLocalProvider: map[string]any{
			"baseUrl": c.OpenAI, "api": "openai-completions", "apiKey": "local",
			"models": []map[string]any{{"id": c.Model, "name": c.Model, "contextWindow": c.Ctx}},
		}}}
		if b, err := marshal(models); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "models.json"), b, 0o600)
		}
	}
	env = slices.DeleteFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, "PI_CODING_AGENT_DIR=") || strings.HasPrefix(kv, "PI_LOCAL_URL=")
	})
	env = append(env, "PI_CODING_AGENT_DIR="+dir, "PI_LOCAL_URL="+c.OpenAI)
	argv = append(argv, "--model", piLocalProvider+"/"+c.Model)
	if c.Effort != "" && c.Effort != "off" {
		argv = append(argv, "--thinking", c.Effort)
	}
	return argv, env
}

const piLocalProvider = "optest"

// request encodes one command. Its id is "<type>:<n>", so a response says what it answers without
// state: a fresh instance reading out.jsonl classifies it the same way.
func (p *pi) request(typ string, extra map[string]any) (string, []byte) {
	p.mu.Lock()
	p.nextID++
	id := typ + ":" + strconv.Itoa(p.nextID)
	p.mu.Unlock()
	m := map[string]any{"id": id, "type": typ}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := marshal(m)
	return id, b
}

func (p *pi) Open(Launch) [][]byte {
	_, b := p.request("get_state", nil)
	return [][]byte{b}
}

// Interrupt is the abort command; pi answers it with a response and ends the run with agent_settled.
func (p *pi) Interrupt() [][]byte {
	_, b := p.request("abort", nil)
	return [][]byte{b}
}

func (p *pi) prompt(text string) (string, []byte) {
	return p.request("prompt", map[string]any{"message": text, "streamingBehavior": "followUp"})
}

// Message always sets followUp: pi starts a run when idle and joins the run when busy, and one
// agent_settled ends both.
func (p *pi) Message(text string) []byte {
	_, b := p.prompt(text)
	return b
}

// MessageWithReply is Message with the response to its request id delivered on the returned channel.
// The caller holds the send serialization, so one slot is enough.
func (p *pi) MessageWithReply(text string) ([]byte, <-chan PromptReply) {
	ch := make(chan PromptReply, 1)
	id, b := p.prompt(text)
	p.mu.Lock()
	p.pending, p.reply = id, ch
	p.mu.Unlock()
	return b, ch
}

// answer resolves the pending raw prompt when the response carries its id.
func (p *pi) answer(in piIn) {
	p.mu.Lock()
	ch := p.reply
	match := ch != nil && in.ID == p.pending
	if match {
		p.pending, p.reply = "", nil
	}
	p.mu.Unlock()
	if match {
		ch <- PromptReply{Handled: in.Success && in.Data.Disposition == "handled", Error: in.Error}
	}
}

type piBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type piMessage struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	Model        string          `json:"model"`
	StopReason   string          `json:"stopReason"`
	ErrorMessage string          `json:"errorMessage"`
	Usage        struct {
		Input      int `json:"input"`
		Output     int `json:"output"`
		CacheRead  int `json:"cacheRead"`
		CacheWrite int `json:"cacheWrite"`
	} `json:"usage"`
}

type piIn struct {
	Type       string    `json:"type"`
	ID         string    `json:"id"`
	Command    string    `json:"command"`
	Success    bool      `json:"success"`
	Error      string    `json:"error"`
	Aborted    bool      `json:"aborted"`
	Message    piMessage `json:"message"`
	ToolCallID string    `json:"toolCallId"`
	Result     struct {
		Content json.RawMessage `json:"content"`
	} `json:"result"`
	IsError bool `json:"isError"`
	Data    struct {
		Disposition   string `json:"disposition"`
		SessionID     string `json:"sessionId"`
		ThinkingLevel string `json:"thinkingLevel"`
		Model         struct {
			ID            string `json:"id"`
			ContextWindow int    `json:"contextWindow"`
		} `json:"model"`
	} `json:"data"`
}

// blocks reads content that is an array of blocks or a bare string.
func (m piMessage) blocks() []piBlock {
	var bs []piBlock
	if json.Unmarshal(m.Content, &bs) == nil {
		return bs
	}
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return []piBlock{{Type: "text", Text: s}}
	}
	return nil
}

func (b piBlock) toolLine() string {
	return toolLine(block{Name: b.Name, Input: b.Arguments})
}

func (m piMessage) walkBlocks(onText func(string), onTool func(b piBlock, line string)) {
	for _, b := range m.blocks() {
		switch b.Type {
		case "text":
			if m.Role != "assistant" || strings.TrimSpace(b.Text) != "" {
				onText(b.Text)
			}
		case "toolCall":
			if onTool != nil {
				onTool(b, cutRunes(b.toolLine(), toolCallRunes))
			}
		}
	}
}

func (p *pi) Parse(line []byte) Record {
	var in piIn
	if json.Unmarshal(line, &in) != nil {
		return Record{Kind: KindOther}
	}
	switch in.Type {
	case "response":
		return p.response(in)
	case "agent_start":
		return Record{Kind: KindOther, Assistant: true}
	case "message_end":
		return p.messageEnd(in.Message)
	case "tool_execution_update":
		return Record{Kind: KindOther, Heartbeat: true}
	case "tool_execution_end":
		if in.ToolCallID == "" {
			return Record{Kind: KindOther}
		}
		return Record{Kind: KindOther, ToolEnds: []string{in.ToolCallID}}
	case "agent_settled":
		return p.settled(in)
	}
	return Record{Kind: KindOther}
}

func (p *pi) response(in piIn) Record {
	switch in.Command {
	case "get_state":
		if !in.Success {
			return Record{Kind: KindOther}
		}
		p.mu.Lock()
		if w := in.Data.Model.ContextWindow; w > 0 {
			p.window = w
		}
		p.mu.Unlock()
		return Record{Kind: KindOther, Conversation: in.Data.SessionID, Model: in.Data.Model.ID, Effort: in.Data.ThinkingLevel, Init: &InitInfo{SessionID: in.Data.SessionID}}
	case "prompt":
		p.answer(in)
		if !in.Success {
			return Record{Kind: KindTurnEnd, Reply: in.Error, IsError: true}
		}
	}
	return Record{Kind: KindOther}
}

func (p *pi) messageEnd(m piMessage) Record {
	switch m.Role {
	case "user":
		var lines []string
		m.walkBlocks(func(t string) { lines = append(lines, splitLines(t, "> ")...) }, nil)
		if len(lines) == 0 {
			return Record{Kind: KindOther}
		}
		return Record{Kind: KindText, Lines: lines}
	case "assistant":
		rec := Record{Kind: KindText, Assistant: true, Model: m.Model}
		var text string
		m.walkBlocks(
			func(t string) {
				text = t
				rec.Lines = append(rec.Lines, splitLines(t, "")...)
			},
			func(b piBlock, line string) {
				if b.ID != "" {
					rec.ToolStarts = append(rec.ToolStarts, ToolCall{ID: b.ID, Line: line})
				}
			},
		)
		p.mu.Lock()
		p.usage.InputTokens += m.Usage.Input
		p.usage.OutputTokens += m.Usage.Output
		p.usage.CacheReadInputTokens += m.Usage.CacheRead
		p.usage.CacheCreationInputTokens += m.Usage.CacheWrite
		p.fill = m.Usage.Input + m.Usage.CacheRead + m.Usage.CacheWrite
		if text != "" {
			p.text = text
		}
		p.stop, p.errText = m.StopReason, m.ErrorMessage
		p.mu.Unlock()
		if len(rec.Lines) == 0 {
			rec.Kind = KindOther
		}
		return rec
	}
	return Record{Kind: KindOther}
}

func (p *pi) settled(in piIn) Record {
	p.mu.Lock()
	defer p.mu.Unlock()
	reply := p.text
	if reply == "" || (p.stop == "error" && p.errText != "") {
		reply = p.errText
	}
	interrupted := in.Aborted || p.stop == "aborted"
	isErr := !interrupted && p.stop == "error"
	if interrupted {
		reply = p.text // the last assistant text, else empty
	} else if reply == "" && isErr {
		reply = "the run ended with an error"
	}
	rec := Record{Kind: KindTurnEnd, Reply: reply, IsError: isErr, Interrupted: interrupted, Usage: p.usage, Context: Context{Used: p.fill, Window: p.window}}
	p.usage, p.fill, p.text, p.stop, p.errText = Usage{}, 0, "", "", ""
	return rec
}

// Entries reads user and assistant messages, one tool entry per toolCall block, and a run or
// prompt that failed. It leaves the state Parse keeps alone.
func (*pi) Entries(line []byte) []Entry {
	var in piIn
	if json.Unmarshal(line, &in) != nil {
		return nil
	}
	switch in.Type {
	case "response":
		if in.Command == "prompt" && !in.Success {
			return []Entry{{Kind: "result", Text: in.Error}}
		}
	case "message_end":
		m := in.Message
		switch m.Role {
		case "user":
			var out []Entry
			m.walkBlocks(func(t string) { out = append(out, Entry{Kind: "user", Text: t}) }, nil)
			return out
		case "assistant":
			var out []Entry
			m.walkBlocks(
				func(t string) { out = append(out, Entry{Kind: "assistant", Text: t, Assets: markdownAssets(t)}) },
				func(b piBlock, line string) {
					out = append(out, Entry{Kind: "tool", Text: line, Tool: b.Name, ID: b.ID})
				},
			)
			if m.StopReason == "error" && m.ErrorMessage != "" {
				out = append(out, Entry{Kind: "result", Text: m.ErrorMessage})
			}
			return limitAssets(out)
		}
	}
	return nil
}

// Call takes the input from the toolCall block with that id and the output from its tool_execution_end.
func (*pi) Call(lines [][]byte, id string) (CallDetail, bool) {
	var d CallDetail
	found := false
	for _, line := range lines {
		var in piIn
		if json.Unmarshal(line, &in) != nil {
			continue
		}
		switch {
		case in.Type == "message_end" && in.Message.Role == "assistant" && !found:
			for _, b := range in.Message.blocks() {
				if b.Type == "toolCall" && b.ID == id {
					found, d.Pending = true, true
					d.Input = claudeCallInput(b.Arguments)
				}
			}
		case in.Type == "tool_execution_end" && in.ToolCallID == id && found:
			d.Pending = false
			d.Failed = in.IsError
			d.Output = resultText(in.Result.Content)
		}
	}
	return d, found
}

// TerminalLog is pi's own session file, which it writes in its terminal as in rpc mode. The node names a
// pi conversation at launch, so "*" adopts nothing.
func (p *pi) TerminalLog(env []string, id string) string {
	if id == "" || id == "*" {
		return ""
	}
	return firstGlob(filepath.Join(p.Home(env), "agent", "sessions", "*", "*_"+id+".jsonl"))
}

// TerminalLines copies the user and assistant message entries as the message_end events rpc mode sends.
func (*pi) TerminalLines(log []byte, after int) ([][]byte, int) {
	return lineLog(log, after, func(line []byte) []byte {
		var e struct {
			Type    string          `json:"type"`
			Message json.RawMessage `json:"message"`
		}
		var m struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(line, &e) != nil || e.Type != "message" || json.Unmarshal(e.Message, &m) != nil || (m.Role != "user" && m.Role != "assistant") {
			return nil
		}
		b, _ := marshal(map[string]any{"type": "message_end", "message": e.Message})
		return b
	})
}

func (p *pi) Caps() Capabilities { return Capabilities{RawSlash: true, LaunchEffort: p.LaunchEffort} }

// LaunchEffort is the last --thinking level of the arguments. pi reports its level at get_state;
// this is the value a row shows before that report.
func (*pi) LaunchEffort(args []string) string { return lastFlagValue(args, "--thinking") }
