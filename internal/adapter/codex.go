package adapter

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/buildinfo"
)

const codexName = "codex-app-server"

// handshakeWait bounds how long Message waits for the conversation id before it sends the turn anyway.
const handshakeWait = 30 * time.Second

// codex speaks the app-server's JSON-RPC over stdio (DESIGN section 17). One instance serves one process.
// States: before the handshake (thread empty, ready open), ready between turns (turn empty), in a turn (turn set).
// turnEnd resets base, fill, errMsg, lastText, finalMsg and turn; window, effort and thread stay across turns.
type codex struct {
	mu       sync.Mutex
	nextID   int
	thread   string
	ready    chan struct{}
	readied  bool
	total    codexTokens // the latest total of the thread
	fill     int         // the latest last-call input of the turn
	window   int         // the latest model context window; it stays across turns
	base     codexTokens // the total at the previous turn end
	errMsg   string      // the message of an error that is not retried
	lastText string      // the latest agent message of the turn
	finalMsg string      // the latest final_answer message of the turn
	effort   string      // the level set by /effort; sent with every later turn
	turn     string      // the id of the turn the harness runs; empty between turns
}

func newCodex() *codex {
	return &codex{ready: make(chan struct{})}
}

func (*codex) Name() string { return codexName }

func (*codex) Slots() []Slot {
	return []Slot{{Name: "codex-auth", Form: SlotFile, Path: "auth.json", Mode: 0o600, Refreshable: true}}
}

// Home is $CODEX_HOME, else $HOME/.codex.
func (*codex) Home(env []string) string {
	if dir, ok := envValue(env, "CODEX_HOME"); ok && dir != "" {
		return dir
	}
	return homeOf(env, ".codex")
}

// TerminalLog is the thread's rollout, which codex writes in its terminal as in app-server.
func (c *codex) TerminalLog(env []string, id string) string {
	if id == "" {
		return ""
	}
	return firstGlob(filepath.Join(c.Home(env), "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
}

// TerminalLines copies the user_message and agent_message events of the rollout as the item/completed
// notifications app-server sends for them.
func (*codex) TerminalLines(log []byte, after int) ([][]byte, int) {
	return lineLog(log, after, func(line []byte) []byte {
		var l struct {
			Type    string `json:"type"`
			Payload struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &l) != nil || l.Type != "event_msg" || strings.TrimSpace(l.Payload.Message) == "" {
			return nil
		}
		var item map[string]any
		switch l.Payload.Type {
		case "user_message":
			item = map[string]any{"type": "userMessage", "content": []any{map[string]string{"type": "text", "text": l.Payload.Message}}}
		case "agent_message":
			item = map[string]any{"type": "agentMessage", "text": l.Payload.Message}
		default:
			return nil
		}
		b, _ := marshal(map[string]any{"method": "item/completed", "params": map[string]any{"item": item}})
		return b
	})
}

func (c *codex) Caps() Capabilities {
	return Capabilities{ReportsConversation: true, EffortLevels: codexEffortLevels, LaunchEffort: c.LaunchEffort, SetEffort: c.SetEffort}
}

func (*codex) Command(l Launch) (argv, env []string) {
	argv = []string{l.Path, "app-server"}
	if l.Terminal {
		argv = []string{l.Path}
		argv = append(argv, l.Args...)
		if l.Model != "" {
			argv = append(argv, "-m", l.Model)
		}
		if l.Instructions != "" {
			argv = append(argv, "-c", "developer_instructions="+tomlString(l.Instructions))
		}
		if l.Conversation != "" {
			argv = append(argv, "resume")
		}
		argv = append(argv, "--dangerously-bypass-approvals-and-sandbox")
		if l.Conversation != "" {
			argv = append(argv, l.Conversation)
		}
	}
	if !l.Terminal {
		argv = append(argv, l.Args...)
	}
	return argv, joinEnv(codexEnv(l.Env), l.ConfigEnv, l.SecretEnv)
}

// codexEnv drops the CODEX_* variables except CODEX_HOME, so a session started from inside a
// Codex session does not take its parent's identity.
func codexEnv(env []string) []string { return dropEnv(env, "CODEX_", "CODEX_HOME") }

func tomlString(s string) string {
	b, _ := marshal(s)
	return strings.TrimSuffix(string(b), "\n")
}

func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return buf.Bytes(), err
}

type rpcRequest struct {
	Method string `json:"method"`
	ID     string `json:"id,omitempty"`
	Params any    `json:"params,omitempty"`
}

// request encodes one line. Its id is "<method>:<n>", so a response says what it answers
// without state: a fresh instance reading out.jsonl classifies it the same way.
func (c *codex) request(method string, params any) []byte {
	c.mu.Lock()
	c.nextID++
	id := method + ":" + strconv.Itoa(c.nextID)
	c.mu.Unlock()
	b, _ := marshal(rpcRequest{Method: method, ID: id, Params: params})
	return b
}

func (*codex) SlashCommands() []SlashCommand {
	return []SlashCommand{
		{Name: "effort", Args: "required", Arg: "level", Summary: "set the reasoning effort for the next turns"},
	}
}

var codexEffortLevels = []string{"low", "medium", "high", "xhigh", "max", "ultra"}

// EffortArgs is the tool args that start a session at level; nil for an adapter that takes no launch effort.
func EffortArgs(a Adapter, level string) []string {
	switch a.Name() {
	case claudeName, agyName, agyACPName:
		return []string{"--effort", level}
	case codexName:
		return []string{"-c", "model_reasoning_effort=" + level}
	}
	return nil
}

func (c *codex) SetEffort(level string) {
	c.mu.Lock()
	c.effort = level
	c.mu.Unlock()
}

func (*codex) LaunchEffort(args []string) string {
	const key = "model_reasoning_effort="
	level := ""
	for i, a := range args {
		v := ""
		switch {
		case (a == "-c" || a == "--config") && i+1 < len(args):
			v = args[i+1]
		case strings.HasPrefix(a, "--config="):
			v = strings.TrimPrefix(a, "--config=")
		}
		if rest, ok := strings.CutPrefix(v, key); ok {
			level = unquote(rest)
		}
	}
	return level
}

// unquote strips one pair of matching quotes.
func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

func (c *codex) Open(l Launch) [][]byte {
	thread := map[string]any{"cwd": l.Dir, "approvalPolicy": "never", "sandbox": "danger-full-access"}
	if l.Instructions != "" {
		thread["developerInstructions"] = l.Instructions
	}
	if l.Model != "" {
		thread["model"] = l.Model
	}
	method := "thread/start"
	if l.Conversation != "" {
		method = "thread/resume"
		thread["threadId"] = l.Conversation
	}
	notified, _ := marshal(rpcRequest{Method: "initialized"})
	return [][]byte{
		c.request("initialize", map[string]any{"clientInfo": map[string]string{"name": "op", "version": buildinfo.Version}}),
		notified,
		c.request(method, thread),
	}
}

// Interrupt names the turn from turn/started. Between turns it has no id to name, and returns nil.
func (c *codex) Interrupt() [][]byte {
	c.mu.Lock()
	thread, turn := c.thread, c.turn
	c.mu.Unlock()
	if thread == "" || turn == "" {
		return nil
	}
	return [][]byte{c.request("turn/interrupt", map[string]any{"threadId": thread, "turnId": turn})}
}

func (c *codex) Message(text string) []byte {
	select {
	case <-c.ready:
	case <-time.After(handshakeWait):
	}
	c.mu.Lock()
	thread, effort := c.thread, c.effort
	c.mu.Unlock()
	params := map[string]any{
		"threadId": thread,
		"input":    []map[string]string{{"type": "text", "text": text}},
	}
	if effort != "" {
		params["effort"] = effort
	}
	return c.request("turn/start", params)
}

// settle records the conversation id, empty when the handshake failed, and releases Message.
func (c *codex) settle(thread string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if thread != "" {
		c.thread = thread
	}
	if !c.readied {
		c.readied = true
		close(c.ready)
	}
}

type codexTokens struct {
	InputTokens       int `json:"inputTokens"`
	CachedInputTokens int `json:"cachedInputTokens"`
	OutputTokens      int `json:"outputTokens"`
}

type codexItem struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Text    string `json:"text"`
	Phase   string `json:"phase"`
	Command string `json:"command"`
	Server  string `json:"server"`
	Tool    string `json:"tool"`
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
	Changes []struct {
		Path string `json:"path"`
	} `json:"changes"`
}

type codexIn struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
	Params struct {
		Item      codexItem `json:"item"`
		WillRetry bool      `json:"willRetry"`
		Error     struct {
			Message string `json:"message"`
		} `json:"error"`
		TokenUsage struct {
			Total              codexTokens `json:"total"`
			Last               codexTokens `json:"last"`
			ModelContextWindow *int        `json:"modelContextWindow"`
		} `json:"tokenUsage"`
		ThreadSettings struct {
			Effort *string `json:"effort"`
		} `json:"threadSettings"`
		Turn struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
			Items []codexItem `json:"items"`
		} `json:"turn"`
	} `json:"params"`
}

func (c *codex) Parse(line []byte) Record {
	var in codexIn
	if json.Unmarshal(line, &in) != nil {
		return Record{Kind: KindOther}
	}
	if in.Method == "" {
		return c.response(in)
	}
	switch in.Method {
	case "item/started":
		return startedItem(in.Params.Item)
	case "item/completed":
		return c.completedItem(in.Params.Item)
	case "turn/started":
		c.mu.Lock()
		c.turn = in.Params.Turn.ID
		c.mu.Unlock()
		return Record{Kind: KindOther, Assistant: true}
	case "thread/settings/updated":
		effort := ""
		if e := in.Params.ThreadSettings.Effort; e != nil {
			effort = *e
		}
		return Record{Kind: KindOther, Effort: effort}
	case "thread/tokenUsage/updated":
		c.mu.Lock()
		c.total = in.Params.TokenUsage.Total
		c.fill = in.Params.TokenUsage.Last.InputTokens
		if w := in.Params.TokenUsage.ModelContextWindow; w != nil && *w > 0 {
			c.window = *w
		}
		c.mu.Unlock()
	case "error":
		if !in.Params.WillRetry {
			c.mu.Lock()
			c.errMsg = in.Params.Error.Message
			c.mu.Unlock()
		}
	case "turn/completed":
		return c.turnEnd(in)
	}
	return Record{Kind: KindOther}
}

func (c *codex) response(in codexIn) Record {
	method, _, _ := strings.Cut(in.ID, ":")
	isThread := method == "thread/start" || method == "thread/resume"
	if in.Error != nil {
		if isThread {
			c.settle("")
		}
		if method == "turn/start" {
			return Record{Kind: KindTurnEnd, Reply: in.Error.Message, IsError: true}
		}
		if method == "turn/interrupt" {
			return Record{Kind: KindOther} // "no active turn to interrupt": the turn ended first
		}
		return Record{Kind: KindText, Lines: []string{in.Error.Message}}
	}
	if !isThread {
		return Record{Kind: KindOther}
	}
	var res struct {
		Thread struct {
			ID              string  `json:"id"`
			ReasoningEffort *string `json:"reasoningEffort"`
		} `json:"thread"`
		Model           string  `json:"model"`
		ReasoningEffort *string `json:"reasoningEffort"`
	}
	_ = json.Unmarshal(in.Result, &res)
	c.settle(res.Thread.ID)
	effort := ""
	switch {
	case res.ReasoningEffort != nil:
		effort = *res.ReasoningEffort
	case res.Thread.ReasoningEffort != nil:
		effort = *res.Thread.ReasoningEffort
	}
	return Record{Kind: KindOther, Conversation: res.Thread.ID, Model: res.Model, Effort: effort}
}

func toolOf(it codexItem) (string, bool) {
	switch it.Type {
	case "commandExecution":
		first, _, _ := strings.Cut(it.Command, "\n")
		return "Bash: " + first, true
	case "fileChange":
		if len(it.Changes) > 0 {
			return "FileChange: " + it.Changes[0].Path, true
		}
		return "FileChange", true
	case "mcpToolCall":
		return it.Server + "." + it.Tool, true
	}
	return "", false
}

// changeAssets are the files a fileChange item names.
func changeAssets(it codexItem) []Asset {
	if it.Type != "fileChange" {
		return nil
	}
	var out []Asset
	for _, ch := range it.Changes {
		if a, ok := writeAsset(ch.Path); ok {
			out = append(out, a)
		}
	}
	return out
}

func startedItem(it codexItem) Record {
	line, ok := toolOf(it)
	if !ok {
		return Record{Kind: KindOther}
	}
	rec := Record{Kind: KindText, Lines: []string{line}, ToolLines: []int{0}, Assistant: true, Assets: assetsOf(limitAssets([]Entry{{Assets: changeAssets(it)}}))}
	if it.ID != "" {
		rec.ToolStarts = []ToolCall{{ID: it.ID, Line: cutRunes(line, toolCallRunes)}}
	}
	return rec
}

func (c *codex) completedItem(it codexItem) Record {
	if _, ok := toolOf(it); ok {
		if it.ID == "" {
			return Record{Kind: KindOther}
		}
		return Record{Kind: KindOther, ToolEnds: []string{it.ID}}
	}
	switch it.Type {
	case "userMessage":
		var lines []string
		for _, part := range it.Content {
			lines = append(lines, splitLines(part.Text, "> ")...)
		}
		if len(lines) == 0 {
			return Record{Kind: KindOther}
		}
		return Record{Kind: KindText, Lines: lines}
	case "agentMessage":
		c.mu.Lock()
		c.lastText = it.Text
		if it.Phase == "final_answer" {
			c.finalMsg = it.Text
		}
		c.mu.Unlock()
		lines := splitLines(it.Text, "")
		return Record{Kind: KindText, Lines: lines, Assistant: true, Assets: assetsOf(limitAssets([]Entry{{Assets: markdownAssets(it.Text)}}))}
	}
	return Record{Kind: KindOther}
}

func (c *codex) turnEnd(in codexIn) Record {
	c.mu.Lock()
	defer c.mu.Unlock()
	turn := in.Params.Turn
	var last, final string
	for _, it := range turn.Items {
		if it.Type != "agentMessage" {
			continue
		}
		last = it.Text
		if it.Phase == "final_answer" {
			final = it.Text
		}
	}
	if last == "" {
		last, final = c.lastText, c.finalMsg
	}
	reply := final
	if reply == "" {
		reply = last
	}
	interrupted := turn.Status == "interrupted"
	isErr := turn.Status != "completed" && !interrupted
	if reply == "" && isErr {
		switch {
		case turn.Error != nil && turn.Error.Message != "":
			reply = turn.Error.Message
		case c.errMsg != "":
			reply = c.errMsg
		default:
			reply = "the turn ended " + turn.Status
		}
	}
	u := Usage{
		InputTokens:          max(0, c.total.InputTokens-c.base.InputTokens-(c.total.CachedInputTokens-c.base.CachedInputTokens)),
		CacheReadInputTokens: max(0, c.total.CachedInputTokens-c.base.CachedInputTokens),
		OutputTokens:         max(0, c.total.OutputTokens-c.base.OutputTokens),
	}
	ctx := Context{Used: c.fill, Window: c.window}
	c.base, c.fill, c.errMsg, c.lastText, c.finalMsg, c.turn = c.total, 0, "", "", "", ""
	return Record{Kind: KindTurnEnd, Reply: reply, IsError: isErr, Interrupted: interrupted, Usage: u, Context: ctx}
}

// Entries reads user and agent messages, one tool entry per started tool item, and a turn that
// failed. It leaves the state Parse keeps alone.
func (c *codex) Entries(line []byte) []Entry {
	var in codexIn
	if json.Unmarshal(line, &in) != nil {
		return nil
	}
	if in.Method == "" {
		if in.Error != nil && strings.HasPrefix(in.ID, "turn/start:") {
			return []Entry{{Kind: "result", Text: in.Error.Message}}
		}
		return nil
	}
	switch in.Method {
	case "item/started":
		it := in.Params.Item
		if line, ok := toolOf(it); ok {
			name, _, _ := strings.Cut(line, ":")
			return limitAssets([]Entry{{Kind: "tool", Text: cutRunes(line, toolCallRunes), Tool: name, ID: it.ID, Assets: changeAssets(it)}})
		}
	case "item/completed":
		it := in.Params.Item
		switch it.Type {
		case "userMessage":
			var out []Entry
			for _, p := range it.Content {
				out = append(out, Entry{Kind: "user", Text: p.Text})
			}
			return out
		case "agentMessage":
			if strings.TrimSpace(it.Text) != "" {
				return limitAssets([]Entry{{Kind: "assistant", Text: it.Text, Assets: markdownAssets(it.Text)}})
			}
		}
	case "turn/completed":
		turn := in.Params.Turn
		if turn.Status == "completed" || turn.Status == "interrupted" {
			return nil
		}
		msg := "the turn ended " + turn.Status
		if turn.Error != nil && turn.Error.Message != "" {
			msg = turn.Error.Message
		}
		return []Entry{{Kind: "result", Text: msg}}
	}
	return nil
}

type codexCallItem struct {
	Type             string          `json:"type"`
	ID               string          `json:"id"`
	Status           string          `json:"status"`
	Command          string          `json:"command"`
	Arguments        json.RawMessage `json:"arguments"`
	Changes          json.RawMessage `json:"changes"`
	AggregatedOutput string          `json:"aggregatedOutput"`
	ExitCode         *int            `json:"exitCode"`
	Result           json.RawMessage `json:"result"`
	Error            json.RawMessage `json:"error"`
}

// Call takes the input from the started item and the output from the completed item with the same id.
func (*codex) Call(lines [][]byte, id string) (CallDetail, bool) {
	var d CallDetail
	found := false
	for _, line := range lines {
		var in struct {
			Method string `json:"method"`
			Params struct {
				Item codexCallItem `json:"item"`
			} `json:"params"`
		}
		if json.Unmarshal(line, &in) != nil || in.Params.Item.ID != id {
			continue
		}
		it := in.Params.Item
		switch in.Method {
		case "item/started":
			if found {
				continue
			}
			found, d.Pending = true, true
			switch {
			case it.Command != "":
				d.Input = it.Command
			case len(it.Arguments) > 0 && string(it.Arguments) != "null":
				d.Input = indentJSON(it.Arguments)
			default:
				d.Input = indentJSON(it.Changes)
			}
		case "item/completed":
			d.Pending = false
			d.Failed = it.Status != "" && it.Status != "completed" || it.ExitCode != nil && *it.ExitCode != 0
			d.Output = it.AggregatedOutput
			if d.Output == "" {
				d.Output = codexResultText(it)
			}
		}
	}
	return d, found
}

func codexResultText(it codexCallItem) string {
	for _, raw := range []json.RawMessage{it.Result, it.Error} {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var r struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &r) == nil {
			var parts []string
			for _, c := range r.Content {
				if c.Text != "" {
					parts = append(parts, c.Text)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "\n")
			}
			if r.Message != "" {
				return r.Message
			}
		}
		return indentJSON(raw)
	}
	return ""
}
