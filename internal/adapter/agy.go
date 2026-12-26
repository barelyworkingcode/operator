package adapter

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const agyName = "agy-stream-json"

var agyEffortLevels = []string{"low", "medium", "high", "xhigh", "max"}

// agy speaks Antigravity CLI's `--input-format stream-json --output-format stream-json`
// protocol (PROTOCOL.md, agy-stream-json). One instance serves one process.
type agy struct {
	mu       sync.Mutex
	parse    agyTurnState
	usage    Usage
	fill     int
	lastText string
	brief    string // the instructions the next non-slash message carries; set by a headless Command

	// entry belongs to Entries and PendingText only; Parse never reads or writes it.
	entry agyTurnState
}

// agyTurnState holds the per-turn text buffer and open tool set for one independent reader (Parse or Entries).
type agyTurnState struct {
	conv        string
	buf         strings.Builder
	lastEmitted string
	said        []string // the trimmed texts flushed this turn; a result.response may repeat any of them
	openTools   map[int]string
}

func (s *agyTurnState) flushText() (string, bool) {
	if s.buf.Len() == 0 {
		return "", false
	}
	text := s.buf.String()
	s.buf.Reset()
	if strings.TrimSpace(text) == "" {
		return "", false
	}
	s.lastEmitted = text
	s.said = append(s.said, strings.TrimSpace(text))
	return text, true
}

func (s *agyTurnState) flushEntry() (Entry, bool) {
	text, ok := s.flushText()
	if !ok {
		return Entry{}, false
	}
	return Entry{Kind: "assistant", Text: text, Assets: markdownAssets(text)}, true
}

func (s *agyTurnState) pendingText() string {
	if s.buf.Len() == 0 {
		return ""
	}
	text := s.buf.String()
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

func (s *agyTurnState) reset() {
	s.buf.Reset()
	s.lastEmitted = ""
	s.said = s.said[:0]
	clear(s.openTools)
}

func newAgy() *agy {
	return &agy{
		parse: agyTurnState{openTools: map[int]string{}},
		entry: agyTurnState{openTools: map[int]string{}},
	}
}

func (*agy) Name() string { return agyName }

func (a *agy) Caps() Capabilities {
	return Capabilities{
		RawSlash:            true,
		SequentialTurns:     true,
		SlashRefusal:        agySlashRefusal,
		ReportsConversation: true,
		ClearByRestart:      true,
		ReportsCache:        true,
		EffortLevels:        agyEffortLevels,
		LaunchEffort:        a.LaunchEffort,
		OmitUnknownEffort:   true,
	}
}

// agyPrintOnly is the slash commands agy answers itself and refuses in a stream-json session: it
// writes "/<cmd> is answered by the CLI itself and is unavailable with --input-format stream-json"
// and the process ends. Skills and custom commands expand in the session and are not listed.
var agyPrintOnly = map[string]bool{
	"/usage": true, "/quota": true, "/credits": true, "/model": true, "/effort": true, "/skills": true,
	"/help": true, "/changelog": true, "/config": true, "/permissions": true, "/hooks": true,
}

// agySlashRefusal is the hint for a slash command word that agy cannot run in a session, "" otherwise.
func agySlashRefusal(word string) string {
	if agyPrintOnly[word] {
		return "run it on its own: agy -p " + word
	}
	return ""
}

// SlashCommands is the one command op runs for agy itself: agy refuses /clear in a session.
func (*agy) SlashCommands() []SlashCommand {
	return []SlashCommand{{Name: "clear", Args: "none", Summary: "start a new conversation; the session keeps its name, folder and transcript"}}
}

// ProbeModel runs `agy -p /model --output-format json` (0 tokens, no conversation) to read
// agy's active model when none was passed on launch. When agy is not signed in it writes
// "Authentication required..." to stderr and blocks; scanning stderr lets us cancel at once
// without keeping or logging stderr (same pattern as ReadLimits).
func (a *agy) ProbeModel(ctx context.Context, l Launch) string {
	if l.Path == "" {
		return ""
	}
	argv := []string{"-p", "/model", "--output-format", "json"}
	if eff := a.LaunchEffort(l.Args); eff != "" {
		argv = append(argv, "--effort", eff)
	}
	if m := lastFlagValue(l.Args, "--model"); m != "" {
		argv = append(argv, "--model", m)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(runCtx, l.Path, argv...)
	cmd.Dir = l.Dir
	cmd.Env = joinEnv(l.Env, l.ConfigEnv, l.SecretEnv)
	stdout, authRequired, waitErr, startErr := runAgy(cmd, cancel)
	if startErr != nil || authRequired || waitErr != nil {
		return ""
	}
	var resp struct {
		Status  string `json:"status"`
		Command struct {
			Name string `json:"name"`
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		} `json:"command"`
	}
	if json.Unmarshal(stdout, &resp) != nil || !strings.EqualFold(resp.Status, "SUCCESS") {
		return ""
	}
	return strings.TrimSpace(resp.Command.Data.ID)
}

// agyWindows is the context window of each model family agy serves, by model-id prefix: agy's
// stream reports usage but no window, and its ids carry effort suffixes (gemini-3.1-pro-high).
var agyWindows = []struct {
	prefix string
	window int
}{{"gemini-", 1048576}, {"claude-", 200000}, {"gpt-oss-", 131072}}

func (*agy) ModelWindow(model string) int {
	for _, w := range agyWindows {
		if strings.HasPrefix(model, w.prefix) {
			return w.window
		}
	}
	return 0
}

func (*agy) Slots() []Slot {
	return []Slot{{Name: "agy-oauth", Form: SlotFile, Path: "antigravity-oauth-token", Mode: 0o600, Refreshable: true}}
}

// Home is $HOME/.gemini/antigravity-cli; agy has no config-dir variable.
func (*agy) Home(env []string) string {
	return homeOf(env, filepath.Join(".gemini", "antigravity-cli"))
}

func (*agy) LaunchEffort(args []string) string { return lastFlagValue(args, "--effort") }

func (a *agy) Command(l Launch) (argv, env []string) {
	if l.Terminal {
		argv = []string{l.Path, "--dangerously-skip-permissions"}
	} else {
		argv = []string{
			l.Path,
			"--input-format", "stream-json",
			"--output-format", "stream-json",
			"--dangerously-skip-permissions",
		}
		// Not --add-dir: agy makes the lexically first workspace folder its working directory, displacing l.Dir.
		a.brief = l.Instructions
	}
	if l.Conversation != "" {
		argv = append(argv, "--conversation", l.Conversation)
	}
	argv = append(argv, l.Args...)
	if l.Model != "" {
		argv = append(argv, "--model", l.Model)
	}
	return argv, joinEnv(l.Env, l.ConfigEnv, l.SecretEnv)
}

func (a *agy) Message(text string) []byte {
	if a.brief != "" && !strings.HasPrefix(text, "/") {
		text = "<op-instructions>\n" + a.brief + "\n</op-instructions>\n" + text
		a.brief = ""
	}
	b, _ := marshal(map[string]any{
		"event":   "user",
		"message": map[string]any{"content": text},
	})
	return b
}

type agyUsage struct {
	InputTokens     int `json:"input_tokens"`
	OutputTokens    int `json:"output_tokens"`
	ThinkingTokens  int `json:"thinking_tokens"`
	CacheReadTokens int `json:"cache_read_tokens"`
	TotalTokens     int `json:"total_tokens"`
}

type agyToolInfo struct {
	Name       string          `json:"name"`
	Parameters json.RawMessage `json:"parameters"`
	Output     string          `json:"output"`
}

type agyStepUpdate struct {
	ConversationID string      `json:"conversation_id"`
	StepIndex      int         `json:"step_index"`
	State          string      `json:"state"`
	StepType       string      `json:"step_type"`
	TextDelta      string      `json:"text_delta"`
	ToolName       string      `json:"tool_name"`
	ToolInfo       agyToolInfo `json:"tool_info"`
	Usage          agyUsage    `json:"usage"`
	SubagentInfo   struct {
		Subagents []agySubagent `json:"subagents"`
	} `json:"subagent_info"`
}

// agySubagent is one subagent of an invoke_subagent step that carries subagent_info instead of tool_info.
type agySubagent struct {
	TypeName       string `json:"type_name"`
	Role           string `json:"role"`
	InitialPrompt  string `json:"initial_prompt"`
	ConversationID string `json:"conversation_id"`
}

type agyResult struct {
	ConversationID string   `json:"conversation_id"`
	Status         string   `json:"status"`
	Response       string   `json:"response"`
	Error          string   `json:"error"`
	Usage          agyUsage `json:"usage"`
}

type agyIn struct {
	Event          string `json:"event"`
	Type           string `json:"type"`
	Text           string `json:"text"`
	ConversationID string `json:"conversation_id"`
	Init           struct {
		Model string `json:"model"`
	} `json:"init"`
	StepUpdate agyStepUpdate `json:"step_update"`
	Result     agyResult     `json:"result"`
}

func (a *agy) Parse(line []byte) Record {
	var in agyIn
	if json.Unmarshal(line, &in) != nil {
		return Record{Kind: KindOther}
	}
	if in.Type == "op_user" {
		return Record{Kind: KindText, Lines: splitLines(in.Text, "> ")}
	}
	switch in.Event {
	case "init":
		a.mu.Lock()
		a.usage, a.fill, a.lastText = Usage{}, 0, ""
		a.parse.reset()
		a.parse.conv = in.ConversationID
		a.mu.Unlock()
		rec := Record{Kind: KindOther, Conversation: in.ConversationID, Model: in.Init.Model}
		if in.ConversationID != "" {
			rec.Init = &InitInfo{SessionID: in.ConversationID}
		}
		return rec
	case "step_update":
		if in.StepUpdate.ConversationID != "" {
			a.mu.Lock()
			a.parse.conv = in.StepUpdate.ConversationID
			a.mu.Unlock()
		}
		rec := a.stepUpdate(in.StepUpdate)
		rec.Conversation = in.StepUpdate.ConversationID
		return rec
	case "result":
		rec := a.turnResult(in.Result)
		rec.Conversation = in.Result.ConversationID
		return rec
	}
	return Record{Kind: KindOther}
}

func (a *agy) stepUpdate(su agyStepUpdate) Record {
	switch su.StepType {
	case "agent_response":
		a.mu.Lock()
		defer a.mu.Unlock()
		if su.TextDelta != "" {
			a.parse.buf.WriteString(su.TextDelta)
		}
		if su.State != "DONE" {
			return Record{Kind: KindOther, Assistant: true}
		}
		a.usage.InputTokens += su.Usage.InputTokens
		a.usage.OutputTokens += su.Usage.OutputTokens
		a.usage.CacheReadInputTokens += su.Usage.CacheReadTokens
		if fill := su.Usage.InputTokens + su.Usage.CacheReadTokens; fill > 0 {
			a.fill = fill
		}
		if text, ok := a.parse.flushText(); ok {
			a.lastText = text
			return Record{
				Kind:      KindText,
				Lines:     splitLines(text, ""),
				Assistant: true,
				Assets:    agyTextAssets(text),
			}
		}
		return Record{Kind: KindOther, Assistant: true}

	case "tool", "subagent":
		name := agyToolName(su)
		line := agyStepLine(name, su)
		a.mu.Lock()
		defer a.mu.Unlock()
		id := agyToolID(a.parse.conv, su.StepIndex)
		if a.parse.openTools == nil {
			a.parse.openTools = map[int]string{}
		}
		openToolRec := func(ends []string) Record {
			var lines []string
			var assets []Asset
			if text, ok := a.parse.flushText(); ok {
				a.lastText = text
				lines = splitLines(text, "")
				assets = agyTextAssets(text)
			}
			toolIdx := len(lines)
			lines = append(lines, line)
			return Record{
				Kind:       KindText,
				Lines:      lines,
				ToolLines:  []int{toolIdx},
				Assistant:  true,
				Assets:     assets,
				ToolStarts: []ToolCall{{ID: id, Line: line}},
				ToolEnds:   ends,
			}
		}
		if su.State == "ACTIVE" {
			if _, ok := a.parse.openTools[su.StepIndex]; !ok {
				a.parse.openTools[su.StepIndex] = id
				return openToolRec(nil)
			}
			return Record{Kind: KindOther, Heartbeat: true}
		}
		if terminal, _ := agyToolTerminal(su.State); terminal {
			if openID, ok := a.parse.openTools[su.StepIndex]; ok {
				delete(a.parse.openTools, su.StepIndex)
				return Record{Kind: KindOther, ToolEnds: []string{openID}}
			}
			return openToolRec([]string{id})
		}
	case "system_message":
		return Record{Kind: KindOther}
	case "user_input":
		return Record{Kind: KindOther, TurnActive: true}
	default:
		// agy writes user_input before it checks --model; any later step means the model was accepted.
		if su.StepType != "" {
			return Record{Kind: KindOther, TurnActive: true, Assistant: true}
		}
	}
	return Record{Kind: KindOther}
}

func (a *agy) turnResult(r agyResult) Record {
	a.mu.Lock()
	defer a.mu.Unlock()
	isErr := r.Status == "ERROR" || r.Error != ""
	var reply, unknownModel string
	if isErr {
		reply = r.Error
		if reply == "" {
			reply = "the turn ended with an error"
		}
		unknownModel = agyUnknownModel(r.Error)
	} else {
		reply = r.Response
		if reply == "" {
			reply = a.lastText
		}
	}
	var lines []string
	var assets []Asset
	if flushed, ok := a.parse.flushText(); ok {
		lines = splitLines(flushed, "")
		assets = agyTextAssets(flushed)
	}
	if !isErr {
		if resp := strings.TrimSpace(r.Response); resp != "" && !slices.Contains(a.parse.said, resp) {
			lines = append(lines, splitLines(r.Response, "")...)
			assets = append(assets, agyTextAssets(r.Response)...)
		}
	}
	u := a.usage
	if u == (Usage{}) {
		u = Usage{
			InputTokens:          r.Usage.InputTokens,
			OutputTokens:         r.Usage.OutputTokens,
			CacheReadInputTokens: r.Usage.CacheReadTokens,
		}
	}
	ctx := Context{Used: a.fill}
	a.usage, a.fill, a.lastText = Usage{}, 0, ""
	a.parse.reset()
	return Record{
		Kind:         KindTurnEnd,
		Lines:        lines,
		Assets:       assets,
		Reply:        reply,
		IsError:      isErr,
		Assistant:    true,
		Usage:        u,
		Context:      ctx,
		Cache:        agyCache,
		UnknownModel: unknownModel,
	}
}

// agyCache is the clock of every agy turn. agy reports no cache lifetime; Gemini documents 1h as the
// default for its explicit caches, so the node takes the 1h tier and clears an idle chief by it.
var agyCache = Cache{Touched: true, Tier: "1h"}

const agyUnknownModelMarker = `invalid model selection (--model "`

func agyUnknownModel(text string) string {
	_, rest, ok := strings.Cut(text, agyUnknownModelMarker)
	if !ok {
		return ""
	}
	name, _, ok := strings.Cut(rest, `"`)
	if !ok {
		return ""
	}
	return name
}

func agyToolID(conv string, stepIndex int) string {
	s := "step-" + strconv.Itoa(stepIndex)
	if conv != "" {
		return conv + ":" + s
	}
	return s
}

func agyStepIndex(id string) (int, bool) {
	if i := strings.LastIndex(id, ":step-"); i >= 0 {
		n, err := strconv.Atoi(id[i+len(":step-"):])
		return n, err == nil
	}
	if after, ok := strings.CutPrefix(id, "step-"); ok {
		n, err := strconv.Atoi(after)
		return n, err == nil
	}
	return 0, false
}

func agyToolTerminal(state string) (terminal, failed bool) {
	switch state {
	case "DONE":
		return true, false
	case "ERROR", "FAILED", "CANCELLED":
		return true, true
	}
	return false, false
}

func agyToolName(su agyStepUpdate) string {
	if su.ToolInfo.Name != "" {
		return su.ToolInfo.Name
	}
	if su.ToolName != "" {
		return su.ToolName
	}
	if su.StepType == "subagent" {
		return "invoke_subagent"
	}
	return ""
}

// agySubagentType is the TypeName of an invoke_subagent call (its own, else its first subagent's), else the tool name.
func agySubagentType(su agyStepUpdate) string {
	var in struct {
		TypeName  string
		Subagents []struct{ TypeName string }
	}
	if json.Unmarshal(su.ToolInfo.Parameters, &in) == nil {
		if s := strings.TrimSpace(in.TypeName); s != "" {
			return s
		}
		if len(in.Subagents) > 0 {
			if s := strings.TrimSpace(in.Subagents[0].TypeName); s != "" {
				return s
			}
		}
	}
	if subs := su.SubagentInfo.Subagents; len(subs) > 0 {
		if s := strings.TrimSpace(subs[0].TypeName); s != "" {
			return s
		}
	}
	return agyToolName(su)
}

// agyTrack holds the subagent steps of the current turn that have not reached a terminal state.
type agyTrack struct {
	conv     string
	open     map[string]bool
	openStep map[int]string
}

func (*agy) NewSubagentTrack() SubagentTrack {
	return &agyTrack{open: map[string]bool{}, openStep: map[int]string{}}
}

func (t *agyTrack) Add(line []byte) {
	var in agyIn
	if json.Unmarshal(line, &in) != nil {
		return
	}
	switch in.Event {
	case "init":
		t.conv = in.ConversationID
		clear(t.open)
		clear(t.openStep)
	case "result":
		clear(t.open)
		clear(t.openStep)
	case "step_update":
		su := in.StepUpdate
		if su.ConversationID != "" {
			t.conv = su.ConversationID
		}
		if su.StepType != "subagent" {
			return
		}
		if terminal, _ := agyToolTerminal(su.State); terminal {
			if openID, ok := t.openStep[su.StepIndex]; ok {
				delete(t.openStep, su.StepIndex)
				delete(t.open, openID)
			} else {
				delete(t.open, agyToolID(t.conv, su.StepIndex))
			}
		} else if su.State == "ACTIVE" {
			if _, ok := t.openStep[su.StepIndex]; !ok {
				id := agyToolID(t.conv, su.StepIndex)
				t.openStep[su.StepIndex] = id
				t.open[id] = true
			}
		}
	}
}

func (t *agyTrack) Running(active, ended bool) map[string]bool {
	if ended || !active || len(t.open) == 0 {
		return nil
	}
	return maps.Clone(t.open)
}

// agyToolLine reads agy's PascalCase parameters (invoke_subagent nests Role and Prompt in Subagents),
// else the lowercase keys toolLine reads.
func agyToolLine(name string, params json.RawMessage) string {
	var in map[string]any
	if json.Unmarshal(params, &in) == nil {
		objs := []map[string]any{in}
		if subs, ok := in["Subagents"].([]any); ok && len(subs) > 0 {
			if sub, ok := subs[0].(map[string]any); ok {
				objs = append(objs, sub)
			}
		}
		for _, m := range objs {
			for _, key := range []string{"CommandLine", "TargetFile", "Path", "Query", "Url", "Role", "Prompt"} {
				if s, ok := m[key].(string); ok && s != "" {
					first, _, _ := strings.Cut(s, "\n")
					return cutRunes(name+": "+first, toolCallRunes)
				}
			}
		}
	}
	return cutRunes(toolLine(block{Name: name, Input: params}), toolCallRunes)
}

// agyStepLine is the tool line of a step; a subagent step without parameters is read from subagent_info.
func agyStepLine(name string, su agyStepUpdate) string {
	if subs := su.SubagentInfo.Subagents; len(su.ToolInfo.Parameters) == 0 && len(subs) > 0 {
		if s := cmp.Or(subs[0].Role, subs[0].InitialPrompt); s != "" {
			first, _, _ := strings.Cut(s, "\n")
			return cutRunes(name+": "+first, toolCallRunes)
		}
	}
	return agyToolLine(name, su.ToolInfo.Parameters)
}

func agyStepInput(su agyStepUpdate) string {
	if len(su.ToolInfo.Parameters) > 0 {
		return agyCallInput(su.ToolInfo.Parameters)
	}
	var prompts []string
	for _, s := range su.SubagentInfo.Subagents {
		if s.InitialPrompt != "" {
			prompts = append(prompts, s.InitialPrompt)
		}
	}
	return strings.Join(prompts, "\n\n")
}

func agyCallInput(params json.RawMessage) string {
	var in map[string]any
	if json.Unmarshal(params, &in) == nil {
		if s, ok := in["CommandLine"].(string); ok && s != "" {
			return s
		}
	}
	return claudeCallInput(params)
}

func agyTextAssets(text string) []Asset {
	return assetsOf(limitAssets([]Entry{{Assets: markdownAssets(text)}}))
}

// EchoUser writes the user's message as an op_user line; agy's own stream carries no user text.
func (a *agy) EchoUser(wrapped string) []byte {
	b, _ := marshal(map[string]string{"type": "op_user", "text": wrapped})
	return b
}

// Entries reads op_user lines, streamed agent_response text, one tool entry per tool step_index
// and assistant/error results. It keeps its own state and never touches Parse's state.
func (a *agy) Entries(line []byte) []Entry {
	var in agyIn
	if json.Unmarshal(line, &in) != nil {
		return nil
	}
	if in.Type == "op_user" {
		user := Entry{Kind: "user", Text: in.Text}
		if e, ok := a.entry.flushEntry(); ok {
			return limitAssets([]Entry{e, user})
		}
		return []Entry{user}
	}
	switch in.Event {
	case "init":
		a.entry.reset()
		a.entry.conv = in.ConversationID
	case "step_update":
		su := in.StepUpdate
		if su.ConversationID != "" {
			a.entry.conv = su.ConversationID
		}
		switch su.StepType {
		case "agent_response":
			if su.TextDelta != "" {
				a.entry.buf.WriteString(su.TextDelta)
			}
			if su.State != "DONE" {
				return nil
			}
			if e, ok := a.entry.flushEntry(); ok {
				return limitAssets([]Entry{e})
			}
		case "tool", "subagent":
			terminal, _ := agyToolTerminal(su.State)
			if su.State != "ACTIVE" && !terminal {
				return nil
			}
			var out []Entry
			if e, ok := a.entry.flushEntry(); ok {
				out = append(out, e)
			}
			if a.entry.openTools == nil {
				a.entry.openTools = map[int]string{}
			}
			if _, ok := a.entry.openTools[su.StepIndex]; !ok {
				id := agyToolID(a.entry.conv, su.StepIndex)
				a.entry.openTools[su.StepIndex] = id
				name := agyToolName(su)
				e := Entry{
					Kind: "tool",
					Text: agyStepLine(name, su),
					Tool: name,
					ID:   id,
				}
				if su.StepType == "subagent" {
					e.Subagent = agySubagentType(su)
				}
				out = append(out, e)
			}
			if len(out) > 0 {
				return limitAssets(out)
			}
		}
	case "result":
		var out []Entry
		if e, ok := a.entry.flushEntry(); ok {
			out = append(out, e)
		}
		r := in.Result
		isErr := r.Status == "ERROR" || r.Error != ""
		if isErr {
			errText := r.Error
			if errText == "" {
				errText = "the turn ended with an error"
			}
			out = append(out, Entry{Kind: "result", Text: errText})
		} else if resp := strings.TrimSpace(r.Response); resp != "" && !slices.Contains(a.entry.said, resp) {
			out = append(out, Entry{
				Kind:   "assistant",
				Text:   r.Response,
				Assets: markdownAssets(r.Response),
			})
		}
		a.entry.reset()
		if len(out) > 0 {
			return limitAssets(out)
		}
	}
	return nil
}

// PendingText returns non-whitespace assistant text still buffered in Entries, or "".
func (a *agy) PendingText() string { return a.entry.pendingText() }

// Call reads the full input and output of the tool call at <conv>:step-<N> or step-<N>.
func (*agy) Call(lines [][]byte, id string) (CallDetail, bool) {
	stepIndex, ok := agyStepIndex(id)
	if !ok {
		return CallDetail{}, false
	}
	var d CallDetail
	found := false
	for _, line := range lines {
		var in agyIn
		if json.Unmarshal(line, &in) != nil {
			continue
		}
		if found && (in.Event == "result" || in.Event == "init") {
			break
		}
		if in.Event != "step_update" {
			continue
		}
		su := in.StepUpdate
		if (su.StepType != "tool" && su.StepType != "subagent") || su.StepIndex != stepIndex {
			continue
		}
		terminal, failed := agyToolTerminal(su.State)
		if !found {
			found = true
			d.Pending = !terminal
			d.Failed = failed
			d.Input = agyStepInput(su)
		}
		if terminal {
			d.Pending = false
			d.Failed = failed
			d.Output = su.ToolInfo.Output
			if d.Output == "" {
				var convs []string
				for _, s := range su.SubagentInfo.Subagents {
					if s.ConversationID != "" {
						convs = append(convs, "conversation "+s.ConversationID)
					}
				}
				d.Output = strings.Join(convs, "\n")
			}
			if d.Input == "" {
				d.Input = agyStepInput(su)
			}
			break
		}
	}
	return d, found
}

// TerminalLog is agy's own log of the conversation, which it writes in its terminal as in stream-json.
func (a *agy) TerminalLog(env []string, conversation string) string {
	if conversation == "" {
		return ""
	}
	return filepath.Join(a.Home(env), "brain", conversation, ".system_generated", "logs", "transcript.jsonl")
}

type agyLogStep struct {
	StepIndex *int   `json:"step_index"`
	Type      string `json:"type"`
	Status    string `json:"status"`
	Content   string `json:"content"`
}

// TerminalLines copies finished user inputs and replies. Tool results (GENERIC) carry source MODEL too,
// so the type decides; a reply step holding only tool calls has no content.
func (a *agy) TerminalLines(log []byte, after int) ([][]byte, int) {
	var out [][]byte
	last := after
	for _, line := range bytes.Split(log, []byte("\n")) {
		var s agyLogStep
		if json.Unmarshal(line, &s) != nil || s.StepIndex == nil {
			continue
		}
		n := *s.StepIndex
		last = max(last, n)
		if n <= after || s.Status != "DONE" || strings.TrimSpace(s.Content) == "" {
			continue
		}
		var b []byte
		switch s.Type {
		case "USER_INPUT":
			b = a.EchoUser(s.Content)
		case "PLANNER_RESPONSE":
			b, _ = marshal(map[string]any{"event": "step_update", "step_update": map[string]any{
				"step_index": n, "state": "DONE", "step_type": "agent_response", "text_delta": s.Content,
			}})
		default:
			continue
		}
		out = append(out, bytes.TrimRight(b, "\n"))
	}
	return out, last
}
