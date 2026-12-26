package main

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
)

// acpMode is true under `acp --stdio`: the stand-in speaks agy's ACP JSON-RPC.
var (
	acpMode  bool
	acpMu    sync.Mutex
	acpOpen  json.RawMessage     // the id of the session/prompt the running turn answers
	acpForks = map[string]bool{} // the session ids session/fork handed out and session/close has not ended
)

func runACP() {
	acpMode = true
	msgs := make(chan string, 1024)
	go func() {
		eachLine(os.Stdin, func(line []byte) { acpRead(line, msgs) })
		close(msgs)
	}()
	h := &harness{id: newUUID(), msgs: msgs}
	for text := range msgs {
		h.turn(text)
	}
	os.Exit(0)
}

func acpRead(line []byte, msgs chan<- string) {
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			SessionID string `json:"sessionId"`
			ModelID   string `json:"modelId"`
			Value     string `json:"value"`
			Prompt    []struct {
				Text string `json:"text"`
			} `json:"prompt"`
			Meta struct {
				Antigravity struct {
					SystemPrompt struct {
						Append *string `json:"append"`
					} `json:"systemPrompt"`
				} `json:"antigravity"`
			} `json:"_meta"`
		} `json:"params"`
	}
	if json.Unmarshal(line, &req) != nil {
		return
	}
	p := req.Params
	switch req.Method {
	case "initialize":
		reply(req.ID, map[string]any{"protocolVersion": 1})
	case "session/new", "session/resume":
		if s := p.Meta.Antigravity.SystemPrompt.Append; s != nil {
			appended, appendedSet = *s, true
		}
		reply(req.ID, map[string]any{"sessionId": newUUID(), "models": map[string]any{"currentModelId": "standin-agy-model"}})
	case "session/set_model":
		reply(req.ID, map[string]any{})
	case "session/set_config_option":
		effortMu.Lock()
		effortLast = p.Value
		effortMu.Unlock()
		reply(req.ID, map[string]any{})
	case "session/fork":
		sid := newUUID()
		acpMu.Lock()
		acpForks[sid] = true
		acpMu.Unlock()
		reply(req.ID, map[string]any{"sessionId": sid})
	case "session/close":
		acpMu.Lock()
		delete(acpForks, p.SessionID)
		acpMu.Unlock()
		reply(req.ID, map[string]any{})
	case "session/cancel":
		interrupt(line, func() {})
	case "session/prompt":
		var parts []string
		for _, b := range p.Prompt {
			parts = append(parts, b.Text)
		}
		text := unwrap(strings.Join(parts, "\n"))
		acpMu.Lock()
		fork := acpForks[p.SessionID]
		acpMu.Unlock()
		if fork {
			// A fork answers at once, beside any held turn.
			note("session/update", map[string]any{"sessionId": p.SessionID, "update": map[string]any{
				"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "btw: " + text},
			}})
			reply(req.ID, map[string]any{"stopReason": "end_turn"})
			return
		}
		noteIgnore(text)
		turnRunning.Store(true)
		acpMu.Lock()
		defer acpMu.Unlock()
		superseded := acpOpen
		acpOpen = req.ID
		msgs <- text
		if superseded != nil {
			// A prompt that arrives mid-turn supersedes the running one: agy answers it at once.
			reply(superseded, map[string]any{"stopReason": "end_turn"})
			note("session/update", map[string]any{"update": map[string]any{
				"sessionUpdate": "tool_call", "toolCallId": "received", "title": "received", "rawInput": map[string]any{"Prompt": firstLine(text)},
			}})
		}
	}
}

func acpChunk(text string) {
	note("session/update", map[string]any{"update": map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text},
	}})
}

// acpEnd answers the prompt the turn runs for.
func acpEnd(stopReason string) {
	acpMu.Lock()
	defer acpMu.Unlock()
	reply(acpOpen, map[string]any{"stopReason": stopReason})
	acpOpen = nil
}
