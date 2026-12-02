package adapter

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"barelyworkingcode/operator/internal/testllm"
)

const claudeName = "claude-stream-json"

type claude struct{ st *claudeStream }

// claudeStream is the top-level text_delta text since the last init, message_start or assistant line.
type claudeStream struct{ text strings.Builder }

func (claude) Name() string { return claudeName }

func (claude) Slots() []Slot {
	return []Slot{{Name: "claude-token", Form: SlotEnv, Env: "CLAUDE_CODE_OAUTH_TOKEN"}}
}

func (claude) Home(env []string) string { return homeOf(env, ".claude") }

func (claude) Command(l Launch) (argv, env []string) {
	idFlag := "--session-id"
	id := l.SessionID
	if l.Resume {
		idFlag = "--resume"
		if l.Conversation != "" {
			id = l.Conversation
		}
	}
	argv = []string{
		l.Path, "-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		"--replay-user-messages",
		"--dangerously-skip-permissions",
		idFlag, id,
	}
	if l.Terminal {
		argv = []string{l.Path, "--dangerously-skip-permissions", idFlag, id}
	}
	if l.Instructions != "" {
		argv = append(argv, "--append-system-prompt", l.Instructions)
	}
	argv = append(argv, l.Args...)
	if l.Model != "" && l.LLM == nil {
		argv = append(argv, "--model", l.Model)
	}
	env = claudeEnv(l.Env)
	if l.LLM != nil {
		argv, env = claudeLocal(argv, env, l.LLM)
	}
	if l.TokenFD != 0 {
		env = append(env, "CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR="+strconv.Itoa(l.TokenFD))
	}
	env = append(env, l.ConfigEnv...)
	return argv, append(env, l.SecretEnv...)
}

// claudeLocal points the session at the lab endpoint. Every ANTHROPIC_* value of the node is dropped, so a
// real key or model never reaches the local endpoint; a --model the session asked for yields to the served one.
func claudeLocal(argv, env []string, c *testllm.Config) ([]string, []string) {
	env = dropEnv(env, "ANTHROPIC_", "")
	env = append(env,
		"ANTHROPIC_BASE_URL="+c.Anthropic,
		"ANTHROPIC_API_KEY=local",
		"ANTHROPIC_MODEL="+c.Model,
		"ANTHROPIC_SMALL_FAST_MODEL="+c.Model,
		"CLAUDE_CODE_ATTRIBUTION_HEADER=0",
		"CLAUDE_CODE_AUTO_COMPACT_WINDOW="+strconv.Itoa(c.Ctx),
	)
	if c.Effort != "" && c.Effort != "off" {
		argv = append(argv, "--effort", c.Effort)
	}
	return argv, env
}

// HasConversation looks for <config dir>/projects/<folder>/<id>.jsonl in any project folder.
func (claude) HasConversation(env []string, id string) bool {
	var dir, home string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok {
			dir = v
		} else if v, ok := strings.CutPrefix(kv, "HOME="); ok {
			home = v
		}
	}
	if dir == "" {
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		dir = filepath.Join(home, ".claude")
	}
	found, _ := filepath.Glob(filepath.Join(dir, "projects", "*", id+".jsonl"))
	return len(found) > 0
}

// claudeEnv drops the CLAUDE* variables except CLAUDE_CONFIG_DIR, so a session started from
// inside a Claude session does not take its parent's identity.
func claudeEnv(env []string) []string { return dropEnv(env, "CLAUDE", "CLAUDE_CONFIG_DIR") }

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

type userLine struct {
	Type    string      `json:"type"`
	Message userMessage `json:"message"`
}

type userMessage struct {
	Role    string      `json:"role"`
	Content []textBlock `json:"content"`
}

type textBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func (claude) SlashCommands() []SlashCommand {
	return []SlashCommand{
		{Name: "clear", Args: "none", Summary: "start a new conversation"},
		{Name: "compact", Args: "optional", Arg: "instructions", Summary: "summarise the conversation to free context"},
		{Name: "model", Args: "required", Arg: "id", Summary: "switch the model for the next turns"},
		{Name: "effort", Args: "required", Arg: "level", Summary: "set the reasoning effort for the next turns"},
	}
}

var claudeEffortLevels = []string{"low", "medium", "high", "xhigh", "max", "auto"}

func (claude) LaunchEffort(args []string) string { return lastFlagValue(args, "--effort") }

// lastFlagValue is the value of the last "flag value" or "flag=value" in args, or "".
func lastFlagValue(args []string, flag string) string {
	level := ""
	for i, a := range args {
		if v, ok := strings.CutPrefix(a, flag+"="); ok {
			level = v
		} else if a == flag && i+1 < len(args) {
			level = args[i+1]
		}
	}
	return level
}

var interruptSeq atomic.Int64

// Interrupt is the control request that ends the running turn. The harness answers it with a
// control_response and the turn's result (PROTOCOL.md, claude-stream-json).
func (claude) Interrupt() [][]byte {
	id := "op-interrupt-" + strconv.FormatInt(interruptSeq.Add(1), 10)
	b, _ := marshal(map[string]any{"type": "control_request", "request_id": id, "request": map[string]string{"subtype": "interrupt"}})
	return [][]byte{b}
}

func (claude) Message(text string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(userLine{Type: "user", Message: userMessage{Role: "user", Content: []textBlock{{Type: "text", Text: text}}}})
	return buf.Bytes()
}

type outLine struct {
	Type            string          `json:"type"`
	Subtype         string          `json:"subtype"`
	SessionID       string          `json:"session_id"`
	SlashCommands   []string        `json:"slash_commands"`
	Result          string          `json:"result"`
	IsError         bool            `json:"is_error"`
	TerminalReason  string          `json:"terminal_reason"` // "completed", or "aborted_*" when an interrupt ended the turn
	Usage           json.RawMessage `json:"usage"`
	ModelUsage      json.RawMessage `json:"modelUsage"`
	Model           string          `json:"model"`
	ParentToolUseID *string         `json:"parent_tool_use_id"`
	IsSynthetic     bool            `json:"isSynthetic"` // the harness wrote this user line, the owner did not
	IsMeta          bool            `json:"isMeta"`
	RateLimitInfo   json.RawMessage `json:"rate_limit_info"`
	Event           struct {
		Type  string `json:"type"`
		Delta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
	} `json:"event"` // a stream_event
	Message struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// claudeRateLimits reads the five_hour and seven_day windows of a rate_limit_info: both from unifiedWindows when the event
// has it, else the one the top-level rateLimitType names. A window with no utilization is skipped.
func claudeRateLimits(raw json.RawMessage) []RateLimit {
	type win struct {
		Utilization *float64 `json:"utilization"` // a fraction: 0.42 is 42 percent
		ResetsAt    int64    `json:"resetsAt"`
	}
	var info struct {
		RateLimitType string `json:"rateLimitType"`
		win
		Unified map[string]win `json:"unifiedWindows"`
	}
	if json.Unmarshal(raw, &info) != nil {
		return nil
	}
	wins := info.Unified
	if len(wins) == 0 {
		wins = map[string]win{info.RateLimitType: info.win}
	}
	var out []RateLimit
	for _, name := range []string{"five_hour", "seven_day"} {
		if w, ok := wins[name]; ok && w.Utilization != nil {
			out = append(out, RateLimit{Window: name, Used: math.Round(*w.Utilization*10000) / 100, ResetsAt: w.ResetsAt})
		}
	}
	return out
}

// abortedTurn is a result that ends a turn an interrupt cut. The harness marks it is_error and
// gives it no result text; terminal_reason is what tells it from a failure.
func (l outLine) abortedTurn() bool {
	return l.Type == "result" && strings.HasPrefix(l.TerminalReason, "aborted_")
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ID        string          `json:"id"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"` // a tool_result: a string, or blocks
	IsError   bool            `json:"is_error"`
	Source    struct {
		Type string `json:"type"`
		Data string `json:"data"`
	} `json:"source"` // an image block
}

func (claude) Parse(line []byte) Record {
	var l outLine
	if err := json.Unmarshal(line, &l); err != nil {
		return Record{Kind: KindOther}
	}
	switch l.Type {
	case "system":
		rec := Record{Kind: KindOther, Model: l.Model}
		if l.Subtype == "init" {
			rec.Init = &InitInfo{SessionID: l.SessionID, Commands: l.SlashCommands}
		}
		return rec
	case "rate_limit_event":
		return Record{Kind: KindOther, RateLimit: claudeRateLimits(l.RateLimitInfo)}
	case "tool_progress":
		return Record{Kind: KindOther, Heartbeat: true}
	case "result":
		// Decoded apart from the line: a usage op cannot read must not stop the turn from ending.
		var u Usage
		if json.Unmarshal(l.Usage, &u) != nil {
			u = Usage{}
		}
		aborted := l.abortedTurn()
		rec := Record{Kind: KindTurnEnd, Reply: l.Result, IsError: l.IsError && !aborted, Interrupted: aborted, Usage: u, Context: claudeContext(l.Usage, l.ModelUsage), Cache: claudeCache(l.Usage)}
		if l.IsError && !aborted {
			rec.UnknownModel = unknownModelOf(l.Result)
		}
		return rec
	case "assistant":
		bs := blocks(l.Message.Content)
		rec := text(bs, "", true)
		if l.ParentToolUseID == nil || *l.ParentToolUseID == "" {
			rec.Model = l.Message.Model
		}
		if l.Message.Model == syntheticModel {
			for _, b := range bs {
				if b.Type == "text" && rec.UnknownModel == "" {
					rec.UnknownModel = unknownModelOf(b.Text)
				}
			}
			rec.Model = ""
		}
		for _, b := range bs {
			if b.Type == "tool_use" && b.ID != "" {
				rec.ToolStarts = append(rec.ToolStarts, ToolCall{ID: b.ID, Line: cutRunes(toolLine(b), toolCallRunes)})
			}
		}
		rec.Assets = assetsOf(claudeEntries(l))
		return rec
	case "user":
		bs := blocks(l.Message.Content)
		rec := text(slices.DeleteFunc(slices.Clone(bs), func(b block) bool { return b.Type == "text" && interruptNotice(b.Text) }), "> ", false)
		for _, b := range bs {
			if b.Type == "tool_result" && b.ToolUseID != "" {
				rec.ToolEnds = append(rec.ToolEnds, b.ToolUseID)
			}
		}
		rec.Assets = assetsOf(claudeEntries(l))
		return rec
	}
	return Record{Kind: KindOther}
}

// claudeContext reads the fill from the last call of the turn: the last "message" entry of
// usage.iterations. The result's own usage sums every call and modelUsage sums the process, so
// neither is the fill. Each part is decoded alone: one op cannot read gives the zero value for it.
func claudeContext(usage, modelUsage json.RawMessage) Context {
	var c Context
	var u struct {
		Iterations []struct {
			Type string `json:"type"`
			Usage
		} `json:"iterations"`
	}
	if json.Unmarshal(usage, &u) == nil {
		for i := len(u.Iterations) - 1; i >= 0; i-- {
			it := u.Iterations[i]
			if it.Type == "" || it.Type == "message" {
				c.Used = it.InputTokens + it.CacheReadInputTokens + it.CacheCreationInputTokens
				break
			}
		}
	}
	var mu map[string]struct {
		ContextWindow int `json:"contextWindow"`
	}
	if json.Unmarshal(modelUsage, &mu) == nil {
		for model, m := range mu {
			if m.ContextWindow > 0 {
				if c.Windows == nil {
					c.Windows = map[string]int{}
				}
				c.Windows[model] = m.ContextWindow
			}
		}
	}
	return c
}

func (claude) Caps() Capabilities {
	return Capabilities{RawSlash: true, ReportsCache: true, EffortLevels: claudeEffortLevels, LaunchEffort: claude{}.LaunchEffort}
}

// claudeCache reads what the last main-thread call did to the cache. The result's own usage sums
// the turn, sub-agent calls included, so only the last "message" entry of usage.iterations names the tier.
// A write split across both tiers counts as "5m", the shorter lifetime.
func claudeCache(usage json.RawMessage) Cache {
	var u struct {
		Iterations []struct {
			Type string `json:"type"`
			Usage
			CacheCreation struct {
				M5 int `json:"ephemeral_5m_input_tokens"`
				H1 int `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		} `json:"iterations"`
	}
	if json.Unmarshal(usage, &u) != nil {
		return Cache{}
	}
	for i := len(u.Iterations) - 1; i >= 0; i-- {
		it := u.Iterations[i]
		if it.Type != "" && it.Type != "message" {
			continue
		}
		c := Cache{Touched: it.CacheReadInputTokens+it.CacheCreationInputTokens > 0}
		switch {
		case it.CacheCreation.M5 > 0:
			c.Tier = "5m"
		case it.CacheCreation.H1 > 0:
			c.Tier = "1h"
		}
		return c
	}
	return Cache{}
}

// syntheticModel is the model name claude gives a message it wrote itself, such as an API error.
const syntheticModel = "<synthetic>"

const unknownModelPrefix = "There's an issue with the selected model ("

// unknownModelOf is the model name in the text claude answers for a model that does not exist or
// that the account cannot use; empty for any other text.
func unknownModelOf(text string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(text), unknownModelPrefix)
	if !ok {
		return ""
	}
	name, _, ok := strings.Cut(rest, ")")
	if !ok {
		return ""
	}
	return name
}

// blocks reads content that is an array of blocks or a bare string.
func blocks(raw json.RawMessage) []block {
	var bs []block
	if json.Unmarshal(raw, &bs) == nil {
		return bs
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []block{{Type: "text", Text: s}}
	}
	return nil
}

func text(bs []block, prefix string, assistant bool) Record {
	var lines []string
	var toolLines []int
	for _, b := range bs {
		switch b.Type {
		case "text":
			lines = append(lines, splitLines(b.Text, prefix)...)
		case "tool_use":
			if assistant {
				toolLines = append(toolLines, len(lines))
				lines = append(lines, toolLine(b))
			}
		}
	}
	if len(lines) == 0 {
		return Record{Kind: KindOther, Assistant: assistant}
	}
	return Record{Kind: KindText, Lines: lines, ToolLines: toolLines, Assistant: assistant}
}

// toolLine is "Name: first line of the input's command, else of its first string value".
func toolLine(b block) string {
	var in map[string]any
	if json.Unmarshal(b.Input, &in) != nil {
		return b.Name
	}
	for _, key := range []string{"command", "file_path", "pattern", "path", "url", "description", "prompt"} {
		if s, ok := in[key].(string); ok && s != "" {
			first, _, _ := strings.Cut(s, "\n")
			return b.Name + ": " + first
		}
	}
	return b.Name
}

// toolCallRunes bounds ToolCall.Line, as last_line is bounded.
const toolCallRunes = 120

func cutRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// Entries reads user text blocks, assistant text and tool_use blocks in order, and the reply of a
// turn that failed. A user line of tool results only has no entry, unless it holds an image: then
// its one entry is the "asset" entry that follows the others of the line.
func (c claude) Entries(line []byte) []Entry {
	var l outLine
	if json.Unmarshal(line, &l) != nil {
		return nil
	}
	if l.ParentToolUseID == nil || *l.ParentToolUseID == "" {
		c.stream(l)
	}
	return claudeEntries(l)
}

// stream keeps the text of top-level stream_event lines until an assistant line commits it.
// An init (a started or resumed process) or a message_start drops what a turn that died mid-stream left behind.
func (c claude) stream(l outLine) {
	switch {
	case l.Type == "assistant", l.Type == "system" && l.Subtype == "init", l.Type == "stream_event" && l.Event.Type == "message_start":
		c.st.text.Reset()
	case l.Type == "stream_event" && l.Event.Type == "content_block_delta" && l.Event.Delta.Type == "text_delta":
		c.st.text.WriteString(l.Event.Delta.Text)
	}
}

// PendingText returns the streamed text no assistant line has committed yet, or "" when it is all whitespace.
func (c claude) PendingText() string {
	text := c.st.text.String()
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

func claudeEntries(l outLine) []Entry {
	switch l.Type {
	case "result":
		if l.IsError && !l.abortedTurn() {
			return []Entry{{Kind: "result", Text: l.Result}}
		}
	case "user":
		if l.ParentToolUseID != nil && *l.ParentToolUseID != "" {
			return nil
		}
		var out []Entry
		bs := blocks(l.Message.Content)
		for _, b := range bs {
			if b.Type != "text" || interruptNotice(b.Text) {
				continue
			}
			if name, ok := skillLoad(l, b.Text); ok {
				out = append(out, Entry{Kind: "skill", Text: b.Text, Tool: name})
				continue
			}
			out = append(out, Entry{Kind: "user", Text: b.Text})
		}
		return limitAssets(withBlockAssets(out, bs, l))
	case "assistant":
		var out []Entry
		bs := blocks(l.Message.Content)
		for _, b := range bs {
			switch b.Type {
			case "text":
				if strings.TrimSpace(b.Text) != "" {
					out = append(out, Entry{Kind: "assistant", Text: b.Text, Assets: markdownAssets(b.Text)})
				}
			case "tool_use":
				e := Entry{Kind: "tool", Text: cutRunes(toolLine(b), toolCallRunes), Tool: b.Name, ID: b.ID}
				if isSubagentTool(b.Name) {
					e.Subagent = subagentType(b)
				}
				if a, ok := writeCallAsset(b); ok {
					e.Assets = []Asset{a}
				}
				out = append(out, e)
			}
		}
		if l.ParentToolUseID != nil && *l.ParentToolUseID != "" {
			for i := range out {
				out[i].Parent = *l.ParentToolUseID
			}
		}
		return limitAssets(withBlockAssets(out, bs, l))
	}
	return nil
}

// interruptNotice is the user line the harness writes into its conversation when an interrupt ends a
// turn. The owner did not type it, so no entry shows it; the cancelled marker stands in its place.
func interruptNotice(text string) bool {
	return text == "[Request interrupted by user]" || text == "[Request interrupted by user for tool use]"
}

const skillLoadPrefix = "Base directory for this skill: "

// skillLoad reads the text the harness adds after a Skill call. Both marks must hold: the harness
// flags the line, and the text opens with the skill's folder. A typed message has neither.
func skillLoad(l outLine, text string) (string, bool) {
	if !(l.IsSynthetic || l.IsMeta) || !strings.HasPrefix(text, skillLoadPrefix) {
		return "", false
	}
	first, _, _ := strings.Cut(strings.TrimPrefix(text, skillLoadPrefix), "\n")
	first = strings.TrimRight(strings.TrimSpace(first), "/\\")
	if i := strings.LastIndexAny(first, "/\\"); i >= 0 {
		first = first[i+1:]
	}
	if first == "" {
		first = "skill"
	}
	return first, true
}

// withBlockAssets appends the "asset" entry that holds the line's image blocks.
func withBlockAssets(out []Entry, bs []block, l outLine) []Entry {
	var assets []Asset
	for i, ib := range imageBlocks(bs, l) {
		assets = append(assets, Asset{Origin: assetOriginBlock, Name: "image-" + strconv.Itoa(i+1), Block: i + 1, Bytes: ib.size})
	}
	if len(assets) == 0 {
		return out
	}
	return append(out, Entry{Kind: "asset", Assets: assets})
}

// writeCallAsset is the file a Write, Edit, MultiEdit or NotebookEdit call names.
func writeCallAsset(b block) (Asset, bool) {
	var key string
	switch b.Name {
	case "Write", "Edit", "MultiEdit":
		key = "file_path"
	case "NotebookEdit":
		key = "notebook_path"
	default:
		return Asset{}, false
	}
	var in map[string]json.RawMessage
	if json.Unmarshal(b.Input, &in) != nil {
		return Asset{}, false
	}
	var path string
	if json.Unmarshal(in[key], &path) != nil {
		return Asset{}, false
	}
	return writeAsset(path)
}

type imageBlock struct {
	data string // base64
	size int    // the decoded size the base64 length implies
}

// imageBlocks are the base64 image blocks of a line in order: top-level ones and those inside a
// tool_result. A line with parent_tool_use_id set has none. Entries and BlockData both count by this list.
func imageBlocks(bs []block, l outLine) []imageBlock {
	if l.ParentToolUseID != nil && *l.ParentToolUseID != "" {
		return nil
	}
	var out []imageBlock
	add := func(b block) {
		if b.Type == "image" && b.Source.Type == "base64" {
			out = append(out, imageBlock{data: b.Source.Data, size: base64Size(b.Source.Data)})
		}
	}
	for _, b := range bs {
		add(b)
		if b.Type == "tool_result" && len(b.Content) > 0 && b.Content[0] == '[' {
			var inner []block
			if json.Unmarshal(b.Content, &inner) == nil {
				for _, ib := range inner {
					add(ib)
				}
			}
		}
	}
	return out
}

func base64Size(s string) int {
	return len(strings.TrimRight(s, "=")) * 3 / 4
}

// BlockData is the n-th image block of the line, decoded.
func (claude) BlockData(line []byte, n int) ([]byte, bool) {
	var l outLine
	if json.Unmarshal(line, &l) != nil || (l.Type != "user" && l.Type != "assistant") {
		return nil, false
	}
	ibs := imageBlocks(blocks(l.Message.Content), l)
	if n < 1 || n > len(ibs) {
		return nil, false
	}
	data, err := base64.StdEncoding.DecodeString(ibs[n-1].data)
	if err != nil {
		return nil, false
	}
	return data, true
}

// Call finds the tool_use with that id and the tool_result that answers it, subagent lines included.
func (claude) Call(lines [][]byte, id string) (CallDetail, bool) {
	var d CallDetail
	found := false
	for _, line := range lines {
		var l outLine
		if json.Unmarshal(line, &l) != nil || (l.Type != "assistant" && l.Type != "user") {
			continue
		}
		for _, b := range blocks(l.Message.Content) {
			switch {
			case b.Type == "tool_use" && b.ID == id && !found:
				found = true
				d.Pending = true
				d.Input = claudeCallInput(b.Input)
			case b.Type == "tool_result" && b.ToolUseID == id:
				d.Pending = false
				d.Failed = b.IsError
				d.Output = resultText(b.Content)
			}
		}
	}
	return d, found
}

func claudeCallInput(raw json.RawMessage) string {
	var in map[string]any
	if json.Unmarshal(raw, &in) == nil {
		if s, ok := in["command"].(string); ok && s != "" {
			return s
		}
	}
	return indentJSON(raw)
}

func indentJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var buf bytes.Buffer
	if json.Indent(&buf, raw, "", "  ") != nil {
		return string(raw)
	}
	return buf.String()
}

// resultText is the text of a tool_result's content; image blocks add nothing.
func resultText(raw json.RawMessage) string {
	var parts []string
	for _, b := range blocks(raw) {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func isSubagentTool(name string) bool { return name == "Agent" || name == "Task" }

func subagentType(b block) string {
	var in struct {
		SubagentType string `json:"subagent_type"`
	}
	if json.Unmarshal(b.Input, &in) == nil {
		if s := strings.TrimSpace(in.SubagentType); s != "" {
			return s
		}
	}
	return b.Name
}

type taskLine struct {
	Type           string `json:"type"`
	Subtype        string `json:"subtype"`
	ToolUseID      string `json:"tool_use_id"`
	TaskID         string `json:"task_id"`
	Status         string `json:"status"`
	IsBackgrounded bool   `json:"is_backgrounded"`
	Patch          struct {
		Status         string `json:"status"`
		IsBackgrounded bool   `json:"is_backgrounded"`
	} `json:"patch"`
	ToolUseResult json.RawMessage `json:"tool_use_result"`
	Message       struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type asyncResult struct {
	IsAsync bool   `json:"isAsync"`
	Status  string `json:"status"`
	AgentID string `json:"agentId"`
}

// claudeTrack tracks open foreground and async background Agent/Task calls across out.jsonl.
type claudeTrack struct {
	fgOpen     map[string]bool
	bgOpen     map[string]bool
	taskToTool map[string]string
}

func (claude) NewSubagentTrack() SubagentTrack {
	return &claudeTrack{fgOpen: map[string]bool{}, bgOpen: map[string]bool{}, taskToTool: map[string]string{}}
}

func (t *claudeTrack) Add(line []byte) {
	fgOpen, bgOpen, taskToTool := t.fgOpen, t.bgOpen, t.taskToTool
	var l taskLine
	if json.Unmarshal(line, &l) != nil {
		return
	}
	switch l.Type {
	case "system":
		switch l.Subtype {
		case "init":
			clear(fgOpen)
			clear(bgOpen)
			clear(taskToTool)
		case "task_started", "task_progress":
			if l.ToolUseID != "" {
				if l.TaskID != "" {
					taskToTool[l.TaskID] = l.ToolUseID
				}
				if l.IsBackgrounded {
					delete(fgOpen, l.ToolUseID)
					bgOpen[l.ToolUseID] = true
				} else {
					fgOpen[l.ToolUseID] = true
				}
			}
		case "task_updated", "task_notification":
			tid := l.ToolUseID
			if tid == "" {
				tid = taskToTool[l.TaskID]
			}
			if l.Subtype == "task_updated" && (l.IsBackgrounded || l.Patch.IsBackgrounded) && tid != "" {
				delete(fgOpen, tid)
				bgOpen[tid] = true
			}
			st := l.Status
			if st == "" {
				st = l.Patch.Status
			}
			switch st {
			case "completed", "failed", "stopped", "killed":
				if tid != "" {
					delete(fgOpen, tid)
					delete(bgOpen, tid)
					if l.TaskID != "" && taskToTool[l.TaskID] == tid {
						delete(taskToTool, l.TaskID)
					}
				}
			}
		}
	case "assistant":
		for _, b := range blocks(l.Message.Content) {
			if b.Type == "tool_use" && isSubagentTool(b.Name) && b.ID != "" {
				fgOpen[b.ID] = true
			}
		}
	case "user":
		var tur asyncResult
		isAsync := json.Unmarshal(l.ToolUseResult, &tur) == nil && (tur.IsAsync || tur.Status == "async_launched")
		for _, b := range blocks(l.Message.Content) {
			if b.Type == "tool_result" && b.ToolUseID != "" {
				delete(fgOpen, b.ToolUseID)
				if isAsync {
					bgOpen[b.ToolUseID] = true
					if tur.AgentID != "" {
						taskToTool[tur.AgentID] = b.ToolUseID
					}
				} else {
					delete(bgOpen, b.ToolUseID)
				}
			}
		}
	case "result":
		clear(fgOpen)
	}
}

func (t *claudeTrack) Running(active, ended bool) map[string]bool {
	if ended {
		return nil
	}
	out := map[string]bool{}
	if active {
		for id := range t.fgOpen {
			out[id] = true
		}
	}
	for id := range t.bgOpen {
		out[id] = true
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
