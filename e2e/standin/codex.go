package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The codex mode is the stand-in for `codex app-server`, as measured on codex-cli 0.163.0: JSON-RPC
// lines on stdin and stdout. It keeps the refusals R1 to R6, R8 and R9 of the real server, and it
// obeys the same `standin <command>` lines as the claude mode.
//
// A thread's conversation is a file under codexThreadDir, one line per message. It exists after the
// thread's first turn, so thread/resume of an id with no turn refuses as the real server does (R4).
// The terminal mode (`standin resume <id>`) reads and writes the same files.

const (
	codexHomeEnv = "CODEX_HOME"
	// codexStoreEnv, when set, is the folder of the conversations; else CODEX_HOME/standin-threads;
	// else ~/.standin/codex-threads.
	codexStoreEnv = "STANDIN_CODEX_HOME"
	errInvalid    = -32600
)

var (
	// codexMode is true in the app-server mode and in the codex terminal.
	codexMode  bool
	uuidFormat = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	cs         = &codexState{threads: map[string]bool{}, commands: map[string]string{}}
)

// codexEffort is the effort the stand-in reports at thread/start and thread/resume: the last
// `-c model_reasoning_effort=<v>` of its argv, else STANDIN_CODEX_EFFORT as the stand-in's config
// default, else none (the reply carries null).
var codexEffort string

const (
	codexEffortEnv = "STANDIN_CODEX_EFFORT"
	codexReportEnv = "STANDIN_CODEX_REPORT"
	// codexLimitsEnv is the JSON that account/rateLimits/read answers as its result; unset, the method is refused.
	codexLimitsEnv = "STANDIN_CODEX_LIMITS"
)

// codexEfforts are the levels the stand-in's model accepts; a turn/start with another fails the turn,
// as the real server does after accepting it.
var codexEfforts = []string{"low", "medium", "high", "xhigh", "max", "ultra"}

var (
	effortMu   sync.Mutex
	effortLast string
)

// codexEffortSeen is the effort of the last turn/start that carried one, "none" before any.
func codexEffortSeen() string {
	effortMu.Lock()
	defer effortMu.Unlock()
	if effortLast == "" {
		return "none"
	}
	return effortLast
}

func effortDefault(args []string) string {
	level := os.Getenv(codexEffortEnv)
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "-c" && args[i] != "--config" {
			continue
		}
		if v, ok := strings.CutPrefix(args[i+1], "model_reasoning_effort="); ok {
			level = strings.Trim(v, `"'`)
		}
	}
	return level
}

func codexThreadDir() string {
	if d := os.Getenv(codexStoreEnv); d != "" {
		return d
	}
	if d := os.Getenv(codexHomeEnv); d != "" {
		return filepath.Join(d, "standin-threads")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".standin", "codex-threads")
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type codexState struct {
	mu       sync.Mutex
	inited   bool
	threads  map[string]bool   // threads started or resumed by this process
	thread   string            // the thread of the latest turn/start
	turnID   string            // the turn that takes messages now; empty when none runs
	turnOpen bool              // turn/started is written for turnID
	items    []map[string]any  // the items of the open turn
	commands map[string]string // the command of each open tool call
	tokens   struct{ in, cached, out int }
	itemSeq  int
}

func note(method string, params map[string]any) {
	emit(map[string]any{"method": method, "params": params})
}

func reply(id json.RawMessage, result any) {
	emit(map[string]any{"id": id, "result": result})
}

func refuse(id json.RawMessage, msg string) {
	emit(map[string]any{"id": id, "error": map[string]any{"code": errInvalid, "message": msg}})
}

func runCodex() {
	codexMode = true
	codexEffort = effortDefault(os.Args[2:])
	msgs := make(chan string, 1024)
	go codexRead(os.Stdin, msgs)
	h := &harness{msgs: msgs}
	for open := true; open; {
		select {
		case text, ok := <-msgs:
			if !ok {
				open = false
				break
			}
			h.id = cs.currentThread()
			cs.ensureTurn()
			h.turn(text)
		case text := <-bgDone:
			h.id = cs.currentThread()
			h.usage = map[string]any{"input_tokens": 0, "output_tokens": 0, "cache_read_input_tokens": 0}
			h.ctx = nil
			cs.ensureTurn()
			h.finish(text)
		}
	}
	for lingering {
		time.Sleep(time.Hour)
	}
	os.Exit(0)
}

func (c *codexState) currentThread() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.thread
}

// ensureTurn writes turn/started once for the turn that is running.
func (c *codexState) ensureTurn() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureTurnLocked()
}

func (c *codexState) ensureTurnLocked() {
	if c.turnOpen {
		return
	}
	if c.turnID == "" {
		c.turnID = newUUID()
	}
	c.turnOpen = true
	note("turn/started", map[string]any{"threadId": c.thread, "turn": c.turnJSON("inProgress", nil)})
}

func (c *codexState) turnJSON(status string, items []map[string]any) map[string]any {
	if items == nil {
		items = []map[string]any{}
	}
	return map[string]any{"id": c.turnID, "status": status, "items": items, "error": nil}
}

func (c *codexState) nextItem() string {
	c.itemSeq++
	return fmt.Sprintf("item-%d", c.itemSeq)
}

// codexRead answers each request line. A line that is not JSON gets no reply (R6).
func codexRead(in *os.File, msgs chan<- string) {
	eachLine(in, func(line []byte) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(line, &req) != nil {
			fmt.Fprintln(os.Stderr, "standin: cannot parse the request line:", strings.TrimSpace(string(line)))
		} else if len(req.ID) > 0 && req.Method == "turn/interrupt" {
			codexInterrupt(line, req.ID, req.Params)
		} else if len(req.ID) > 0 {
			codexRequest(req.ID, req.Method, req.Params, msgs)
		}
	})
	close(msgs)
}

type threadParams struct {
	ThreadID              string `json:"threadId"`
	Cwd                   string `json:"cwd"`
	DeveloperInstructions string `json:"developerInstructions"`
	Model                 string `json:"model"`
}

func codexRequest(id json.RawMessage, method string, raw json.RawMessage, msgs chan<- string) {
	if method == "initialize" {
		var p struct {
			ClientInfo *struct{ Name string } `json:"clientInfo"`
		}
		_ = json.Unmarshal(raw, &p)
		cs.mu.Lock()
		again := cs.inited
		if p.ClientInfo != nil {
			cs.inited = true
		}
		cs.mu.Unlock()
		switch {
		case again:
			refuse(id, "Already initialized")
		case p.ClientInfo == nil:
			refuse(id, "Invalid request: missing field `clientInfo`")
		default:
			cwd, _ := os.Getwd()
			reply(id, map[string]any{"userAgent": "standin/" + version, "codexHome": cwd})
		}
		return
	}
	cs.mu.Lock()
	inited := cs.inited
	cs.mu.Unlock()
	if !inited {
		refuse(id, "Not initialized")
		return
	}
	switch method {
	case "thread/start", "thread/resume":
		codexThread(id, method, raw)
	case "turn/start":
		codexTurn(id, raw, msgs)
	case "account/rateLimits/read":
		if limits := os.Getenv(codexLimitsEnv); limits != "" {
			reply(id, json.RawMessage(limits))
			return
		}
		refuse(id, fmt.Sprintf("Invalid request: unknown variant `%s`", method))
	default:
		refuse(id, fmt.Sprintf("Invalid request: unknown variant `%s`", method))
	}
}

func codexThread(id json.RawMessage, method string, raw json.RawMessage) {
	var p threadParams
	_ = json.Unmarshal(raw, &p)
	thread := p.ThreadID
	if method == "thread/start" {
		thread = newUUID()
	} else {
		if !uuidFormat.MatchString(thread) {
			refuse(id, "invalid thread id: "+thread)
			return
		}
		if _, err := os.Stat(conversationPath(thread)); err != nil {
			refuse(id, "no rollout found for thread id "+thread)
			return
		}
	}
	if p.Model != "" {
		modelArg = p.Model
	}
	if p.DeveloperInstructions != "" {
		appended, appendedSet = p.DeveloperInstructions, true
	}
	cs.mu.Lock()
	cs.threads[thread] = true
	cs.thread = thread
	cs.mu.Unlock()
	cwd := p.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	result := map[string]any{
		"thread": map[string]any{"id": thread, "cwd": cwd}, "cwd": cwd,
		"approvalPolicy": "never", "sandbox": map[string]any{"type": "dangerFullAccess"},
	}
	if m := modelName(); m != "" {
		result["model"] = m
	}
	var effort any
	if codexEffort != "" {
		effort = codexEffort
	}
	// STANDIN_CODEX_REPORT overrides what the server reports, whatever -c says: a level, or "none" for null.
	if r := os.Getenv(codexReportEnv); r == "none" {
		effort = nil
	} else if r != "" {
		effort = r
	}
	result["reasoningEffort"] = effort
	result["thread"].(map[string]any)["reasoningEffort"] = effort
	reply(id, result)
	note("mcpServer/startupStatus/updated", map[string]any{"name": "standin", "status": "ready"})
	note("thread/status/changed", map[string]any{"threadId": thread, "status": map[string]any{"type": "idle"}})
}

// codexTurn takes one turn/start. While a turn runs, the message joins it and gets its id (R8).
func codexTurn(id json.RawMessage, raw json.RawMessage, msgs chan<- string) {
	var p struct {
		ThreadID string `json:"threadId"`
		Effort   string `json:"effort"`
		Input    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"input"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Input == nil {
		refuse(id, "Invalid request: missing field `input`")
		return
	}
	if !uuidFormat.MatchString(p.ThreadID) {
		refuse(id, "invalid thread id: "+p.ThreadID)
		return
	}
	cs.mu.Lock()
	known := cs.threads[p.ThreadID]
	cs.mu.Unlock()
	if !known {
		refuse(id, "thread not found: "+p.ThreadID)
		return
	}
	var parts []string
	for _, in := range p.Input {
		if in.Type == "text" {
			parts = append(parts, in.Text)
		}
	}
	text := strings.Join(parts, "\n")

	cs.mu.Lock()
	cs.thread = p.ThreadID
	if cs.turnID == "" {
		cs.turnID = newUUID()
	}
	turn := cs.turnID
	cs.mu.Unlock()
	reply(id, map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress", "items": []any{}}})

	cs.mu.Lock()
	cs.ensureTurnLocked()
	item := map[string]any{
		"type": "userMessage", "id": cs.nextItem(),
		"content": []any{map[string]any{"type": "text", "text": text}},
	}
	cs.items = append(cs.items, item)
	note("item/started", map[string]any{"threadId": p.ThreadID, "turnId": turn, "item": item})
	note("item/completed", map[string]any{"threadId": p.ThreadID, "turnId": turn, "item": item})
	cs.mu.Unlock()

	text = unwrap(text)
	// `standin settings-effort <level|none>` is the app-server announcing a settings change; the
	// real trigger is unmeasured.
	for _, c := range commands(text) {
		if c.name == "settings-effort" {
			var effort any
			if c.arg != "none" {
				effort = c.arg
			}
			note("thread/settings/updated", map[string]any{"threadId": p.ThreadID, "threadSettings": map[string]any{"effort": effort}})
		}
	}
	if p.Effort != "" {
		effortMu.Lock()
		effortLast = p.Effort
		effortMu.Unlock()
		if !slices.Contains(codexEfforts, p.Effort) {
			text += "\nstandin fail unsupported effort " + p.Effort
		}
	}
	noteIgnore(text)
	turnRunning.Store(true)
	msgs <- text
	for _, c := range commands(text) {
		if c.name == "deaf" {
			time.Sleep(24 * time.Hour)
		}
	}
}

// codexInterrupt answers turn/interrupt as measured on codex-cli 0.164.0: an empty result and then
// turn/completed with status "interrupted"; with no turn running, an error. The tool's command item
// is left open and the partial text is not completed.
func codexInterrupt(line []byte, id json.RawMessage, raw json.RawMessage) {
	var p struct {
		TurnID string `json:"turnId"`
	}
	_ = json.Unmarshal(raw, &p)
	cs.mu.Lock()
	open, current := cs.turnOpen, cs.turnID
	cs.mu.Unlock()
	if !open || (p.TurnID != "" && p.TurnID != current) {
		recordInterrupt(line)
		refuse(id, "no active turn to interrupt")
		return
	}
	interrupt(line, func() { reply(id, map[string]any{}) })
}

// codexInterrupted ends the open turn as an interrupt does: thread idle, turn/completed interrupted.
func codexInterrupted() {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.ensureTurnLocked()
	note("thread/status/changed", map[string]any{"threadId": cs.thread, "status": map[string]any{"type": "idle"}})
	note("turn/completed", map[string]any{"threadId": cs.thread, "turn": cs.turnJSON("interrupted", nil)})
	cs.turnID, cs.turnOpen, cs.items, cs.commands = "", false, nil, map[string]string{}
}

// codexAssistant writes a text block as a commentary message and a tool_use block as a started command.
func codexAssistant(block map[string]any) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.ensureTurnLocked()
	switch block["type"] {
	case "text":
		text, _ := block["text"].(string)
		cs.agentMessage(text, "commentary")
	case "tool_use":
		input, _ := block["input"].(map[string]any)
		command, _ := input["command"].(string)
		tool, _ := block["id"].(string)
		cs.commands[tool] = command
		note("item/started", map[string]any{"threadId": cs.thread, "turnId": cs.turnID, "item": commandItem(tool, command, "inProgress")})
	}
}

// codexJournal plays one Claude-shaped journal line as items: text and tool_use blocks as
// messages and started commands, a tool_result as the command's end.
func codexJournal(line string) {
	var l struct {
		Message struct {
			Content []map[string]any `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal([]byte(line), &l) != nil {
		return
	}
	for _, b := range l.Message.Content {
		switch b["type"] {
		case "text", "tool_use":
			codexAssistant(b)
		case "tool_result":
			id, _ := b["tool_use_id"].(string)
			codexToolEnd(id)
		}
	}
}

func commandItem(id, command, status string) map[string]any {
	return map[string]any{
		"type": "commandExecution", "id": id, "command": command, "cwd": "/", "status": status,
		"commandActions": []any{}, "source": "agent",
	}
}

func (c *codexState) agentMessage(text, phase string) {
	item := map[string]any{"type": "agentMessage", "id": c.nextItem(), "text": text, "phase": phase}
	c.items = append(c.items, item)
	note("item/started", map[string]any{"threadId": c.thread, "turnId": c.turnID, "item": map[string]any{
		"type": "agentMessage", "id": item["id"], "text": "", "phase": phase,
	}})
	note("item/agentMessage/delta", map[string]any{"threadId": c.thread, "turnId": c.turnID, "itemId": item["id"], "delta": text})
	note("item/completed", map[string]any{"threadId": c.thread, "turnId": c.turnID, "item": item})
}

func codexToolEnd(id string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	item := commandItem(id, cs.commands[id], "completed")
	delete(cs.commands, id)
	cs.items = append(cs.items, item)
	note("item/completed", map[string]any{"threadId": cs.thread, "turnId": cs.turnID, "item": item})
}

// codexFinish ends the turn: the final answer, the token totals, and turn/completed. A turn that
// failed writes an error that is not retried and no answer.
func codexFinish(h *harness, text string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.ensureTurnLocked()
	status := "completed"
	var turnErr any
	if h.failMsg != "" {
		status, turnErr = "failed", map[string]any{"message": h.failMsg}
		note("error", map[string]any{
			"threadId": cs.thread, "turnId": cs.turnID, "willRetry": false,
			"error": map[string]any{"message": h.failMsg},
		})
	} else {
		cs.agentMessage(text, "final_answer")
	}
	if h.usage != nil {
		n := func(key string) int {
			v, _ := h.usage[key].(int)
			return v
		}
		cs.tokens.cached += n("cache_read_input_tokens")
		cs.tokens.in += n("input_tokens") + n("cache_read_input_tokens")
		cs.tokens.out += n("output_tokens")
		usage := map[string]any{"total": map[string]any{
			"inputTokens": cs.tokens.in, "cachedInputTokens": cs.tokens.cached, "outputTokens": cs.tokens.out,
			"totalTokens": cs.tokens.in + cs.tokens.out, "reasoningOutputTokens": 0, "cacheWriteInputTokens": 0,
		}}
		if h.ctx != nil {
			usage["last"] = map[string]any{
				"inputTokens": h.ctx.used(), "cachedInputTokens": h.ctx.cacheRead, "outputTokens": 0,
				"totalTokens": h.ctx.used(), "reasoningOutputTokens": 0, "cacheWriteInputTokens": 0,
			}
			usage["modelContextWindow"] = nil
			if h.ctx.window > 0 {
				usage["modelContextWindow"] = h.ctx.window
			}
		}
		note("thread/tokenUsage/updated", map[string]any{
			"threadId": cs.thread, "turnId": cs.turnID, "tokenUsage": usage,
		})
	}
	turn := cs.turnJSON(status, cs.items)
	turn["error"] = turnErr
	note("turn/completed", map[string]any{"threadId": cs.thread, "turn": turn})
	cs.turnID, cs.turnOpen, cs.items = "", false, nil
}

// parseCodexTerminalArgs accepts the argv of the codex terminal: [-c key=value] [resume] the bypass
// flag [id]. It returns the conversation id, empty for a new one.
func parseCodexTerminalArgs(args []string) (id string, resume bool, err error) {
	bypass := false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-c":
			if i+1 >= len(args) {
				return "", false, fmt.Errorf("-c needs a value")
			}
			i++
			if v, ok := strings.CutPrefix(args[i], "developer_instructions="); ok {
				text, uerr := strconv.Unquote(v)
				if uerr != nil {
					text = v
				}
				appended, appendedSet = text, true
			}
		case a == "-m":
			if i+1 >= len(args) {
				return "", false, fmt.Errorf("-m needs a value")
			}
			i++
			modelArg = args[i]
		case a == "resume":
			resume = true
		case a == "--dangerously-bypass-approvals-and-sandbox":
			bypass = true
		case !strings.HasPrefix(a, "-") && resume && id == "":
			id = a
		default:
			return "", false, fmt.Errorf("unknown argument %q", a)
		}
	}
	if !bypass {
		return "", false, fmt.Errorf("needs --dangerously-bypass-approvals-and-sandbox")
	}
	if resume && id == "" {
		return "", false, fmt.Errorf("resume needs a conversation id")
	}
	return id, resume, nil
}

// codexTerminalID is the conversation the codex terminal opens: the id it was told to resume,
// else a new one. Like the real tool, a resume of an id with no conversation is refused.
func codexTerminalID(args []string) (string, error) {
	codexMode = true
	id, resume, err := parseCodexTerminalArgs(args)
	if err != nil {
		return "", err
	}
	if !resume {
		return newUUID(), nil
	}
	if !uuidFormat.MatchString(id) {
		return "", fmt.Errorf("invalid thread id: %s", id)
	}
	if _, serr := os.Stat(conversationPath(id)); serr != nil {
		fmt.Fprintln(os.Stderr, "no rollout found for thread id "+id)
		os.Exit(1)
	}
	return id, nil
}

// writeRollout leaves the file the real codex flushes at a thread's first turn: a session_meta line
// under CODEX_HOME/sessions/YYYY/MM/DD. An existing rollout of the thread is kept. It returns the rollout's path.
func writeRollout(id string) string {
	home := os.Getenv(codexHomeEnv)
	if home == "" {
		h, _ := os.UserHomeDir()
		home = filepath.Join(h, ".codex")
	}
	now := time.Now().UTC()
	dir := filepath.Join(home, "sessions", now.Format("2006"), now.Format("01"), now.Format("02"))
	if m, _ := filepath.Glob(filepath.Join(home, "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl")); len(m) > 0 {
		return m[0]
	}
	cwd, _ := os.Getwd()
	meta, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{
		"id": id, "cwd": cwd, "timestamp": now.Format(time.RFC3339Nano)}})
	if os.MkdirAll(dir, 0o700) != nil {
		return ""
	}
	path := filepath.Join(dir, "rollout-"+now.Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
	_ = os.WriteFile(path, append(meta, '\n'), 0o600)
	return path
}

// codexTyped logs each line of standin-typed in the working folder to the thread's rollout as a turn typed in
// the terminal: a user_message and the agent_message "typed: <line>".
func codexTyped(id string) {
	path := writeRollout(id)
	for _, l := range readLines("standin-typed") {
		for _, m := range [][2]string{{"user_message", l}, {"agent_message", "typed: " + l}} {
			b, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": m[0], "message": m[1]}})
			appendLine(path, string(b))
		}
	}
}
