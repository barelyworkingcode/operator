package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const agyStoreEnv = "STANDIN_AGY_HOME"

type agyStandinUsage struct{ in, out, cacheRead int }

type agyState struct {
	mu       sync.Mutex
	id       string
	step     int
	turns    int
	cumUsage agyStandinUsage
}

func agyStoreDir() string {
	if d := os.Getenv(agyStoreEnv); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".standin", "agy")
}

func agyFile(id string) string { return filepath.Join(agyStoreDir(), id) }

func agyRemember(id, line string) { appendLine(agyFile(id), line) }

func agyEarlier(id string) []string { return readLines(agyFile(id)) }

func runAgyModel(args []string) {
	var model, effort string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--model" && i+1 < len(args):
			i++
			model = args[i]
		case strings.HasPrefix(a, "--model="):
			model = strings.TrimPrefix(a, "--model=")
		case a == "--effort" && i+1 < len(args):
			i++
			effort = args[i]
		case strings.HasPrefix(a, "--effort="):
			effort = strings.TrimPrefix(a, "--effort=")
		}
	}
	id := "standin-agy-model"
	switch {
	case os.Getenv("STANDIN_NO_MODEL") != "":
		id = ""
	case model != "":
		id = model
	case effort != "":
		id = "standin-agy-" + effort
	}
	emit(map[string]any{
		"conversation_id": "",
		"status":          "SUCCESS",
		"command": map[string]any{
			"name": "model",
			"data": map[string]any{"id": id},
		},
	})
	os.Exit(0)
}

func runAgy(args []string) {
	s := &agyState{}
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--conversation" && i+1 < len(args):
			i++
			s.id = args[i]
		case a == "--model" && i+1 < len(args):
			i++
			modelArg = args[i]
		case (a == "--input-format" || a == "--output-format" || a == "--effort") && i+1 < len(args):
			i++
		}
	}
	if s.id == "" {
		s.id = newUUID()
	}
	onTerm(func() {
		s.mu.Lock()
		turns, usage := s.turns, s.cumUsage
		s.mu.Unlock()
		emit(map[string]any{
			"event": "result",
			"result": map[string]any{
				"conversation_id": s.id,
				"status":          "ERROR",
				"error":           "interrupted",
				"num_turns":       turns,
				"usage":           agyUsageMap(usage),
			},
		})
		os.Exit(0)
	})
	cwd, _ := os.Getwd()
	initObj := map[string]any{
		"cwd":             cwd,
		"tools":           []string{"bash"},
		"permission_mode": "always-proceed",
	}
	if modelArg != "" && os.Getenv("STANDIN_NO_MODEL") == "" {
		initObj["model"] = modelArg
	}
	emit(map[string]any{
		"event":           "init",
		"conversation_id": s.id,
		"init":            initObj,
	})

	eachLine(os.Stdin, func(line []byte) {
		var m struct {
			Event   string `json:"event"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &m) == nil && m.Event == "user" {
			s.turn(unwrap(takeInstructions(m.Message.Content)))
		}
	})
	os.Exit(0)
}

func (s *agyState) nextStep() int {
	idx := s.step
	s.step++
	return idx
}

func agyUsageMap(u agyStandinUsage) map[string]any {
	return map[string]any{
		"input_tokens":      u.in,
		"output_tokens":     u.out,
		"thinking_tokens":   0,
		"cache_read_tokens": u.cacheRead,
		"total_tokens":      u.in + u.out + u.cacheRead,
	}
}

func (s *agyState) turn(text string) {
	earlier := agyEarlier(s.id)
	agyRemember(s.id, firstLine(text))

	emit(map[string]any{
		"event": "step_update",
		"step_update": map[string]any{
			"conversation_id": s.id,
			"step_index":      s.nextStep(),
			"state":           "DONE",
			"step_type":       "user_input",
		},
	})

	s.mu.Lock()
	s.turns++
	turns, usage := s.turns, s.cumUsage
	s.mu.Unlock()
	if strings.HasPrefix(modelArg, "unknown-") {
		emit(map[string]any{
			"event": "result",
			"result": map[string]any{
				"conversation_id": s.id,
				"status":          "ERROR",
				"error":           fmt.Sprintf("invalid model selection (--model %q)", modelArg),
				"num_turns":       turns,
				"usage":           agyUsageMap(usage),
			},
		})
		return
	}

	reply := "echo: " + firstLine(text)
	u := agyStandinUsage{in: 10, out: 5}
	failMsg := ""
	for _, c := range commands(text) {
		switch c.name {
		case "prompt-has":
			reply = promptHas(c.arg)
		case "recall":
			reply = "recall: " + strings.Join(earlier, " | ")
		case "env-digest":
			reply = envDigestReply(c.arg)
		case "sh":
			reply += " " + runShell(c.arg)
		case "usage":
			v := parseInts(c.arg, 3)
			u = agyStandinUsage{in: v[0], out: v[1], cacheRead: v[2]}
		case "tool":
			fifo, cmdLine, _ := strings.Cut(c.arg, " ")
			cmdLine = strings.TrimSpace(cmdLine)
			idx := s.nextStep()
			emit(map[string]any{
				"event": "step_update",
				"step_update": map[string]any{
					"conversation_id": s.id,
					"step_index":      idx,
					"state":           "ACTIVE",
					"step_type":       "tool",
					"tool_name":       "bash",
					"tool_info": map[string]any{
						"name":       "bash",
						"parameters": map[string]any{"command": cmdLine},
					},
				},
			})
			waitFifo(fifo)
			emit(map[string]any{
				"event": "step_update",
				"step_update": map[string]any{
					"conversation_id": s.id,
					"step_index":      idx,
					"state":           "DONE",
					"step_type":       "tool",
					"tool_name":       "bash",
					"tool_info": map[string]any{
						"name":       "bash",
						"parameters": map[string]any{"command": cmdLine},
						"output":     "ok: " + cmdLine,
					},
				},
			})
		case "journal":
			journal(c.arg)
		case "hold":
			waitFifo(c.arg)
		case "fail":
			failMsg = "standin: the turn failed"
			if c.arg != "" {
				failMsg = c.arg
			}
		}
	}

	if failMsg != "" {
		emit(map[string]any{
			"event": "result",
			"result": map[string]any{
				"conversation_id": s.id,
				"status":          "ERROR",
				"error":           failMsg,
				"num_turns":       s.turns,
				"usage":           agyUsageMap(s.cumUsage),
			},
		})
		return
	}

	runes := []rune(reply)
	mid := len(runes) / 2
	p1, p2 := string(runes[:mid]), string(runes[mid:])
	respIdx := s.nextStep()
	if p1 != "" {
		emit(map[string]any{
			"event": "step_update",
			"step_update": map[string]any{
				"conversation_id": s.id,
				"step_index":      respIdx,
				"state":           "ACTIVE",
				"step_type":       "agent_response",
				"text_delta":      p1,
			},
		})
	}
	emit(map[string]any{
		"event": "step_update",
		"step_update": map[string]any{
			"conversation_id": s.id,
			"step_index":      respIdx,
			"state":           "ACTIVE",
			"step_type":       "agent_response",
			"text_delta":      p2,
		},
	})
	emit(map[string]any{
		"event": "step_update",
		"step_update": map[string]any{
			"conversation_id": s.id,
			"step_index":      respIdx,
			"state":           "DONE",
			"step_type":       "agent_response",
			"usage":           agyUsageMap(u),
		},
	})

	agyLog(s.id, [2]string{"USER_INPUT", text}, [2]string{"PLANNER_RESPONSE", reply})
	s.mu.Lock()
	s.cumUsage.in += u.in
	s.cumUsage.out += u.out
	s.cumUsage.cacheRead += u.cacheRead
	turns, usage = s.turns, s.cumUsage
	s.mu.Unlock()
	emit(map[string]any{
		"event": "result",
		"result": map[string]any{
			"conversation_id": s.id,
			"status":          "SUCCESS",
			"response":        reply,
			"num_turns":       turns,
			"usage":           agyUsageMap(usage),
		},
	})
}

// agyLogPath is where agy keeps its own log of a conversation, in stream-json and in its terminal.
func agyLogPath(id string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs", "transcript.jsonl")
}

// agyLog appends steps, each a type and its content, numbered after the log's highest step.
func agyLog(id string, steps ...[2]string) {
	path := agyLogPath(id)
	next := 0
	for _, l := range readLines(path) {
		var s struct {
			StepIndex int `json:"step_index"`
		}
		if json.Unmarshal([]byte(l), &s) == nil && s.StepIndex >= next {
			next = s.StepIndex + 1
		}
	}
	for _, st := range steps {
		source := "MODEL"
		if st[0] == "USER_INPUT" {
			source = "USER_EXPLICIT"
		}
		b, _ := json.Marshal(map[string]any{"step_index": next, "source": source, "type": st[0], "status": "DONE", "content": st[1]})
		appendLine(path, string(b))
		next++
	}
}

// agyTyped logs each line of standin-typed in the working folder as a turn typed in the terminal, with a
// tool result between the input and the reply.
func agyTyped(id string) {
	for _, l := range readLines("standin-typed") {
		agyLog(id, [2]string{"USER_INPUT", l}, [2]string{"GENERIC", "tool output: " + l}, [2]string{"PLANNER_RESPONSE", "typed: " + l})
	}
}

// takeInstructions keeps the <op-instructions> block op puts at the head of an agy process's first message as the
// appended prompt, and returns the message after it.
func takeInstructions(content string) string {
	rest, ok := strings.CutPrefix(content, "<op-instructions>\n")
	if !ok {
		return content
	}
	brief, msg, ok := strings.Cut(rest, "\n</op-instructions>\n")
	if !ok {
		return content
	}
	appended, appendedSet = brief, true
	return msg
}
