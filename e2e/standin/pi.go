package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The pi mode is the stand-in for `pi --mode rpc`, as measured on pi 1.4.0: JSONL commands on
// stdin, events on stdout. It answers get_state, prompt and a line that is not JSON, and obeys the
// same `standin <command>` lines as the claude mode: echo (the default), hold, fail, usage, tool
// and recall, and refuse <text>, which answers the prompt with success false.
//
// A prompt that arrives while a run is open joins the run, and one agent_settled ends both. A
// session's conversation is a file under piStoreDir, one line per message, so a second start with
// the same --session-id recalls the earlier messages.

const (
	// piStoreEnv, when set, is the folder of the conversations; else ~/.standin/pi.
	piStoreEnv = "STANDIN_PI_HOME"
	piWindow   = 100000
	piModel    = "standin/pi-model"
)

type piState struct {
	mu      sync.Mutex
	session string
	model   string
	running bool
	pending []string
	calls   int
}

var ps = &piState{}

func piStoreDir() string {
	if d := os.Getenv(piStoreEnv); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".standin", "pi")
}

func piFile(id string) string { return filepath.Join(piStoreDir(), id) }

func piRemember(id, line string) { appendLine(piFile(id), line) }

func piEarlier(id string) []string { return readLines(piFile(id)) }

func runPi(args []string) {
	ps.model = piModel
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--session-id":
			ps.session = args[i+1]
		case "--model":
			ps.model = args[i+1]
		case "--append-system-prompt":
			appended, appendedSet = args[i+1], true
		}
	}
	if strings.HasPrefix(ps.model, "unknown-") {
		fmt.Fprintf(os.Stderr, "Error: Model %q not found\n", ps.model)
		os.Exit(1)
	}
	if ps.session == "" {
		ps.session = newUUID()
	}
	eachLine(os.Stdin, ps.command)
	// A run in flight ends before the process does, as pi settles a run when its input closes.
	for {
		ps.mu.Lock()
		running := ps.running
		ps.mu.Unlock()
		if !running {
			os.Exit(0)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func piResponse(id, command string, success bool, extra map[string]any) {
	m := map[string]any{"type": "response", "command": command, "success": success}
	if id != "" {
		m["id"] = id
	}
	for k, v := range extra {
		m[k] = v
	}
	emit(m)
}

func (s *piState) command(line []byte) {
	var cmd struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if json.Unmarshal(line, &cmd) != nil {
		piResponse("", "parse", false, map[string]any{"error": "Failed to parse command: invalid JSON"})
		return
	}
	switch cmd.Type {
	case "get_state":
		piResponse(cmd.ID, "get_state", true, map[string]any{"data": map[string]any{
			"sessionId":     s.session,
			"thinkingLevel": "medium",
			"isStreaming":   s.isRunning(),
			"model":         map[string]any{"id": s.model, "contextWindow": piWindow},
		}})
	case "abort":
		// Expected, not measured: pi answers abort with a response, and the run ends with an
		// agent_settled that has aborted true.
		interrupt(line, func() { piResponse(cmd.ID, "abort", true, nil) })
	case "prompt":
		if strings.HasPrefix(cmd.Message, "/") && unwrap(cmd.Message) == cmd.Message {
			// A raw slash line is a command pi handles itself: the bytes land in pi-slash in the working
			// folder, and the response says handled with no run.
			_ = os.WriteFile("pi-slash", []byte(cmd.Message), 0o600)
			piResponse(cmd.ID, "prompt", true, map[string]any{"data": map[string]any{"disposition": "handled"}})
			return
		}
		noteIgnore(unwrap(cmd.Message))
		turnRunning.Store(true)
		for _, c := range commands(unwrap(cmd.Message)) {
			if c.name == "refuse" {
				// refuse <text>: pi declines the prompt and starts no run.
				piResponse(cmd.ID, "prompt", false, map[string]any{"error": c.arg})
				return
			}
		}
		piResponse(cmd.ID, "prompt", true, nil)
		s.mu.Lock()
		s.pending = append(s.pending, unwrap(cmd.Message))
		start := !s.running
		s.running = true
		s.mu.Unlock()
		if start {
			go s.run()
		}
	default:
		piResponse(cmd.ID, cmd.Type, false, map[string]any{"error": "Unknown command: " + cmd.Type})
	}
}

func (s *piState) isRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *piState) next() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		return "", false
	}
	text := s.pending[0]
	s.pending = s.pending[1:]
	return text, true
}

// run takes the messages of one run until none is left, then settles. The last check and the end
// of the run are one step, so a prompt either joins the run or starts the next one.
func (s *piState) run() {
	emit(map[string]any{"type": "agent_start"})
	for {
		s.mu.Lock()
		if len(s.pending) == 0 {
			emit(map[string]any{"type": "agent_end", "messages": []any{}})
			emit(map[string]any{"type": "agent_settled", "aborted": false})
			s.running = false
			turnRunning.Store(false)
			drainInterrupt()
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		text, _ := s.next()
		if s.turn(text) {
			s.mu.Lock()
			s.pending = nil
			emit(map[string]any{"type": "agent_end", "messages": []any{}})
			emit(map[string]any{"type": "agent_settled", "aborted": true})
			s.running = false
			turnRunning.Store(false)
			drainInterrupt()
			s.mu.Unlock()
			return
		}
	}
}

type piUsage struct{ in, out, cache int }

func piUsageJSON(u piUsage) map[string]any {
	return map[string]any{"input": u.in, "output": u.out, "cacheRead": u.cache, "cacheWrite": 0, "totalTokens": u.in + u.out}
}

func piMessageEnd(msg map[string]any) {
	emit(map[string]any{"type": "message_start", "message": msg})
	emit(map[string]any{"type": "message_end", "message": msg})
}

func (s *piState) assistant(content []any, u piUsage, stop, errMsg string) {
	msg := map[string]any{
		"role": "assistant", "content": content, "api": "openai-completions", "provider": "standin",
		"model": s.model, "usage": piUsageJSON(u), "stopReason": stop, "timestamp": time.Now().UnixMilli(),
	}
	if errMsg != "" {
		msg["errorMessage"] = errMsg
	}
	emit(map[string]any{"type": "turn_start"})
	emit(map[string]any{"type": "message_update", "message": msg})
	piMessageEnd(msg)
	emit(map[string]any{"type": "turn_end", "message": msg})
}

// turn answers one message. It reports an interrupt: the run ends aborted.
func (s *piState) turn(text string) bool {
	earlier := piEarlier(s.session)
	piRemember(s.session, firstLine(text))
	piMessageEnd(map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": text}}, "timestamp": time.Now().UnixMilli()})
	reply := "echo: " + firstLine(text)
	u := piUsage{in: 10, out: 5}
	failMsg := ""
	for _, c := range commands(text) {
		switch c.name {
		case "hold":
			if waitFifo(c.arg) {
				s.assistant([]any{}, u, "aborted", "")
				return true
			}
		case "fail":
			failMsg = "standin: the turn failed"
			if c.arg != "" {
				failMsg = c.arg
			}
		case "usage":
			v := parseInts(c.arg, 3)
			u = piUsage{in: v[0], out: v[1], cache: v[2]}
		case "recall":
			reply = "recall: " + strings.Join(earlier, " | ")
		case "prompt-has":
			reply = promptHas(c.arg)
		case "tool":
			// tool <fifo> <command line>: a bash call that stays open until the FIFO's EOF.
			fifo, cmdLine, _ := strings.Cut(c.arg, " ")
			s.calls++
			id := fmt.Sprintf("call_standin_%d", s.calls)
			args := map[string]any{"command": strings.TrimSpace(cmdLine)}
			call := map[string]any{"type": "toolCall", "id": id, "name": "bash", "arguments": args}
			s.assistant([]any{call}, u, "toolUse", "")
			emit(map[string]any{"type": "tool_execution_start", "toolCallId": id, "toolName": "bash", "args": args})
			emit(map[string]any{"type": "tool_execution_update", "toolCallId": id, "toolName": "bash", "args": args})
			interrupted := waitFifo(fifo)
			result := map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok: " + strings.TrimSpace(cmdLine)}}}
			emit(map[string]any{"type": "tool_execution_end", "toolCallId": id, "toolName": "bash", "result": result, "isError": interrupted})
			if interrupted {
				s.assistant([]any{}, u, "aborted", "")
				return true
			}
		}
	}
	if failMsg != "" {
		s.assistant([]any{}, u, "error", failMsg)
		return false
	}
	s.assistant([]any{map[string]any{"type": "text", "text": reply}}, u, "stop", "")
	return false
}

// piTyped logs each line of standin-typed in the working folder to a pi session file of the conversation, as pi writes it
// in its terminal: a user message and the assistant's reply "typed: <line>".
func piTyped(id string) {
	home, _ := os.UserHomeDir()
	path := filepath.Join(home, ".pi", "agent", "sessions", "standin", "0_"+id+".jsonl")
	for _, l := range readLines("standin-typed") {
		for _, m := range [][2]string{{"user", l}, {"assistant", "typed: " + l}} {
			b, _ := json.Marshal(map[string]any{"type": "message", "message": map[string]any{
				"role": m[0], "content": []any{map[string]any{"type": "text", "text": m[1]}},
			}})
			appendLine(path, string(b))
		}
	}
}
