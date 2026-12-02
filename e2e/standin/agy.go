package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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

func agyRemember(id, line string) {
	if os.MkdirAll(agyStoreDir(), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(agyFile(id), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line + "\n")
}

func agyEarlier(id string) []string {
	b, _ := os.ReadFile(agyFile(id))
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func loadAddDirInstructions(dir string) {
	b, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		return
	}
	if appendedSet && appended != "" {
		appended += "\n"
	}
	appended += string(b)
	appendedSet = true
}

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
		case a == "--add-dir" && i+1 < len(args):
			i++
			loadAddDirInstructions(args[i])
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

	r := bufio.NewReader(os.Stdin)
	for {
		line, err := r.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var m struct {
				Event   string `json:"event"`
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &m) == nil && m.Event == "user" {
				s.turn(unwrap(m.Message.Content))
			}
		}
		if err != nil {
			os.Exit(0)
		}
	}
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
			f := strings.Fields(c.arg)
			n := func(i int) int {
				if i < len(f) {
					v, _ := strconv.Atoi(f[i])
					return v
				}
				return 0
			}
			u = agyStandinUsage{in: n(0), out: n(1), cacheRead: n(2)}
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
