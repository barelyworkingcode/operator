package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const agyName = "agy-stream-json"

var agyEffortLevels = []string{"low", "medium", "high", "xhigh", "max"}

// agy speaks Antigravity CLI's `--input-format stream-json --output-format stream-json`
// protocol (PROTOCOL.md, agy-stream-json). One instance serves one process.
type agy struct {
	mu          sync.Mutex
	buf         strings.Builder
	usage       Usage
	fill        int
	lastText    string
	emittedText bool
	openTools   map[int]bool

	// entryBuf, entryEmitted and entryTools belong to Entries only; Parse never reads or writes them.
	entryBuf     strings.Builder
	entryEmitted bool
	entryTools   map[int]bool
}

func newAgy() *agy {
	return &agy{
		openTools:  map[int]bool{},
		entryTools: map[int]bool{},
	}
}

func (*agy) Name() string { return agyName }

func (a *agy) Caps() Capabilities {
	return Capabilities{
		RawSlash:            true,
		SlashRefusal:        agySlashRefusal,
		ReportsConversation: true,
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
	env := append([]string{}, l.Env...)
	env = append(env, l.ConfigEnv...)
	cmd.Env = append(env, l.SecretEnv...)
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

func (*agy) Slots() []Slot {
	return []Slot{{Name: "agy-oauth", Form: SlotFile, Path: "antigravity-oauth-token", Mode: 0o600, Refreshable: true}}
}

// Home is $HOME/.gemini/antigravity-cli; agy has no config-dir variable.
func (*agy) Home(env []string) string {
	return homeOf(env, filepath.Join(".gemini", "antigravity-cli"))
}

func (*agy) LaunchEffort(args []string) string { return lastFlagValue(args, "--effort") }

func (*agy) Command(l Launch) (argv, env []string) {
	if l.Terminal {
		argv = []string{l.Path, "--dangerously-skip-permissions"}
	} else {
		argv = []string{
			l.Path,
			"--input-format", "stream-json",
			"--output-format", "stream-json",
			"--dangerously-skip-permissions",
		}
	}
	if l.Conversation != "" {
		argv = append(argv, "--conversation", l.Conversation)
	}
	if l.Instructions != "" && l.SessionDir != "" {
		dir := filepath.Join(l.SessionDir, "agy-instructions")
		if os.MkdirAll(dir, 0o700) == nil && os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(l.Instructions), 0o600) == nil {
			argv = append(argv, "--add-dir", dir)
		}
	}
	argv = append(argv, l.Args...)
	if l.Model != "" {
		argv = append(argv, "--model", l.Model)
	}
	env = append([]string{}, l.Env...)
	env = append(env, l.ConfigEnv...)
	return argv, append(env, l.SecretEnv...)
}

func (*agy) Message(text string) []byte {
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
		rec := Record{Kind: KindOther, Conversation: in.ConversationID, Model: in.Init.Model}
		if in.ConversationID != "" {
			rec.Init = &InitInfo{SessionID: in.ConversationID}
		}
		return rec
	case "step_update":
		return a.stepUpdate(in.StepUpdate)
	case "result":
		return a.turnResult(in.Result)
	}
	return Record{Kind: KindOther}
}

func (a *agy) stepUpdate(su agyStepUpdate) Record {
	switch su.StepType {
	case "agent_response":
		a.mu.Lock()
		defer a.mu.Unlock()
		if su.TextDelta != "" {
			a.buf.WriteString(su.TextDelta)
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
		text := a.buf.String()
		a.buf.Reset()
		if strings.TrimSpace(text) != "" {
			a.lastText = text
			a.emittedText = true
			return Record{
				Kind:      KindText,
				Lines:     splitLines(text, ""),
				Assistant: true,
				Assets:    assetsOf(limitAssets([]Entry{{Assets: markdownAssets(text)}})),
			}
		}
		return Record{Kind: KindOther, Assistant: true}

	case "tool":
		id := agyToolID(su.StepIndex)
		name := agyToolName(su)
		line := agyToolLine(name, su.ToolInfo.Parameters)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.openTools == nil {
			a.openTools = map[int]bool{}
		}
		switch su.State {
		case "ACTIVE":
			if !a.openTools[su.StepIndex] {
				a.openTools[su.StepIndex] = true
				return Record{
					Kind:       KindText,
					Lines:      []string{line},
					ToolLines:  []int{0},
					Assistant:  true,
					ToolStarts: []ToolCall{{ID: id, Line: line}},
				}
			}
			return Record{Kind: KindOther, Heartbeat: true}
		case "DONE":
			if a.openTools[su.StepIndex] {
				delete(a.openTools, su.StepIndex)
				return Record{Kind: KindOther, ToolEnds: []string{id}}
			}
			return Record{
				Kind:       KindText,
				Lines:      []string{line},
				ToolLines:  []int{0},
				Assistant:  true,
				ToolStarts: []ToolCall{{ID: id, Line: line}},
				ToolEnds:   []string{id},
			}
		}
	case "user_input", "system_message":
		return Record{Kind: KindOther}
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
	if a.buf.Len() > 0 {
		flushed := a.buf.String()
		a.buf.Reset()
		if strings.TrimSpace(flushed) != "" {
			lines = splitLines(flushed, "")
			assets = assetsOf(limitAssets([]Entry{{Assets: markdownAssets(flushed)}}))
		}
	}
	if len(lines) == 0 && !isErr && !a.emittedText && strings.TrimSpace(r.Response) != "" {
		lines = splitLines(r.Response, "")
		assets = assetsOf(limitAssets([]Entry{{Assets: markdownAssets(r.Response)}}))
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
	a.usage, a.fill, a.lastText, a.emittedText = Usage{}, 0, "", false
	a.buf.Reset()
	clear(a.openTools)
	return Record{
		Kind:         KindTurnEnd,
		Lines:        lines,
		Assets:       assets,
		Reply:        reply,
		IsError:      isErr,
		Assistant:    true,
		Usage:        u,
		Context:      ctx,
		UnknownModel: unknownModel,
	}
}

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

func agyToolID(stepIndex int) string { return "step-" + strconv.Itoa(stepIndex) }

func agyToolName(su agyStepUpdate) string {
	if su.ToolInfo.Name != "" {
		return su.ToolInfo.Name
	}
	return su.ToolName
}

func agyToolLine(name string, params json.RawMessage) string {
	return cutRunes(toolLine(block{Name: name, Input: params}), toolCallRunes)
}

// EchoUser writes the user's message as an op_user line; agy's own stream carries no user text.
func (a *agy) EchoUser(wrapped string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]string{"type": "op_user", "text": wrapped})
	return b.Bytes()
}

// Entries reads op_user lines, streamed agent_response text, one tool entry per tool step_index
// and assistant/error results. It keeps its own state and never touches Parse's state.
func (a *agy) Entries(line []byte) []Entry {
	var in agyIn
	if json.Unmarshal(line, &in) != nil {
		return nil
	}
	if in.Type == "op_user" {
		return []Entry{{Kind: "user", Text: in.Text}}
	}
	switch in.Event {
	case "step_update":
		su := in.StepUpdate
		switch su.StepType {
		case "agent_response":
			if su.TextDelta != "" {
				a.entryBuf.WriteString(su.TextDelta)
			}
			if su.State != "DONE" {
				return nil
			}
			if e, ok := a.flushEntryBuf(); ok {
				return limitAssets([]Entry{e})
			}
		case "tool":
			if su.State != "ACTIVE" && su.State != "DONE" {
				return nil
			}
			var out []Entry
			if e, ok := a.flushEntryBuf(); ok {
				out = append(out, e)
			}
			if a.entryTools == nil {
				a.entryTools = map[int]bool{}
			}
			if !a.entryTools[su.StepIndex] {
				a.entryTools[su.StepIndex] = true
				name := agyToolName(su)
				out = append(out, Entry{
					Kind: "tool",
					Text: agyToolLine(name, su.ToolInfo.Parameters),
					Tool: name,
					ID:   agyToolID(su.StepIndex),
				})
			}
			if len(out) > 0 {
				return limitAssets(out)
			}
		}
	case "result":
		var out []Entry
		if e, ok := a.flushEntryBuf(); ok {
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
		} else if !a.entryEmitted && strings.TrimSpace(r.Response) != "" {
			out = append(out, Entry{
				Kind:   "assistant",
				Text:   r.Response,
				Assets: markdownAssets(r.Response),
			})
		}
		a.entryBuf.Reset()
		a.entryEmitted = false
		if len(out) > 0 {
			return limitAssets(out)
		}
	}
	return nil
}

func (a *agy) flushEntryBuf() (Entry, bool) {
	if a.entryBuf.Len() == 0 {
		return Entry{}, false
	}
	text := a.entryBuf.String()
	a.entryBuf.Reset()
	if strings.TrimSpace(text) == "" {
		return Entry{}, false
	}
	a.entryEmitted = true
	return Entry{
		Kind:   "assistant",
		Text:   text,
		Assets: markdownAssets(text),
	}, true
}

// PendingText returns non-whitespace assistant text still buffered in Entries, or "".
func (a *agy) PendingText() string {
	if a.entryBuf.Len() == 0 {
		return ""
	}
	text := a.entryBuf.String()
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

// Call reads the full input and output of the tool call at step-<N>.
func (*agy) Call(lines [][]byte, id string) (CallDetail, bool) {
	rawIdx, ok := strings.CutPrefix(id, "step-")
	if !ok {
		return CallDetail{}, false
	}
	stepIndex, err := strconv.Atoi(rawIdx)
	if err != nil {
		return CallDetail{}, false
	}
	var d CallDetail
	found := false
	for _, line := range lines {
		var in agyIn
		if json.Unmarshal(line, &in) != nil || in.Event != "step_update" {
			continue
		}
		su := in.StepUpdate
		if su.StepType != "tool" || su.StepIndex != stepIndex {
			continue
		}
		if !found {
			found = true
			d.Pending = su.State != "DONE"
			d.Input = claudeCallInput(su.ToolInfo.Parameters)
		}
		if su.State == "DONE" {
			d.Pending = false
			d.Output = su.ToolInfo.Output
			if d.Input == "" {
				d.Input = claudeCallInput(su.ToolInfo.Parameters)
			}
		}
	}
	return d, found
}
