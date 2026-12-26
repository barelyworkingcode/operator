package usage

// verb: usage
// owns: internal/adapter/claude.go, internal/adapter/claude_limits.go, internal/usage/, internal/session/turn.go

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

const (
	topLevelEvent = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":4102444800,"rateLimitType":"five_hour","utilization":0.42,"isUsingOverage":false}}`
	partialEvent  = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","rateLimitType":"seven_day","utilization":0.79,"unifiedWindows":{"five_hour":{"utilization":0.9,"resetsAt":1000000000,"status":"allowed"},"seven_day":{"utilization":0.79,"resetsAt":4102448400,"status":"allowed_warning"}}}}`
	unifiedEvent  = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","rateLimitType":"seven_day","utilization":0.79,"unifiedWindows":{"five_hour":{"utilization":0.1,"resetsAt":4102444800,"status":"allowed"},"seven_day":{"utilization":0.79,"resetsAt":4102448400,"status":"allowed_warning","surpassedThreshold":0.75}}}}`
)

var windowLabels = map[string]string{"five_hour": "5 hr", "seven_day": "7 day"}

// evidence: claude 2.1.330 on the chief node writes rate_limit_event lines (top-level fields and unifiedWindows) in its stream-json turns;
// claude 2.1.x `-p /usage --output-format json` on a subscription login prints the Current session and Current week lines.
func TestClaudeRateLimitEvent(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	now := time.Now().UTC()
	session, week := now.Add(2*time.Hour).Truncate(time.Minute), now.Add(72*time.Hour).Truncate(time.Hour)
	usage := "You are currently using your subscription to power your Claude Code usage\n\nCurrent session: 19% used · resets " + session.Format("Jan 2, 3:04pm") +
		" (UTC)\nCurrent week (all models): 23% used · resets " + week.Format("Jan 2, 3pm") + " (UTC)\nCurrent week (Fable): 0% used · resets Dec 13, 12am (UTC)\n"
	cases := []struct {
		name    string
		line    string
		file    bool
		usage   string // what a `claude` first on PATH answers to -p /usage; empty: the stand-in, which gives no window
		restart bool
		want    map[string]float64
		resets  map[string]int64
	}{
		{"top-level", topLevelEvent, false, "", false, map[string]float64{"five_hour": 42}, nil},
		{"unified", unifiedEvent, false, usage, true, map[string]float64{"five_hour": 10, "seven_day": 79}, nil},
		{"partial", partialEvent, true, "", false, map[string]float64{"five_hour": 33, "seven_day": 79}, nil},
		{"probe", "", false, usage, false, map[string]float64{"five_hour": 19, "seven_day": 23}, map[string]int64{"five_hour": session.Unix(), "seven_day": week.Unix()}},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			env := []string{"OP_USAGE_POLL=on", "STANDIN_RATE_LIMIT=" + c.line}
			calls := filepath.Join(t.TempDir(), "probe-calls")
			if c.usage != "" {
				bin := t.TempDir()
				payload, _ := json.Marshal(map[string]any{"type": "result", "is_error": false, "num_turns": 0, "total_cost_usd": 0, "result": c.usage})
				stub := "#!/bin/sh\n[ \"$*\" = '-p /usage --output-format json --no-session-persistence' ] || exit 2\necho call >>'" + calls + "'\ncat <<'EOF'\n" + string(payload) + "\nEOF\n"
				if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(stub), 0o755); err != nil {
					t.Fatal(err)
				}
				env = append(env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			}
			opts := []fx.NodeOpt{fx.NoJoin()}
			for _, kv := range env {
				k, v, _ := strings.Cut(kv, "=")
				opts = append(opts, fx.Env(k, v))
			}
			node := f.StartNode(t, "usage-rl", opts...)
			if c.file {
				dir := filepath.Join(node.Home, ".claude", "state")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				doc := fmt.Sprintf(`{"captured_at": %d, "rate_limits": {"five_hour": {"used_percentage": 33, "resets_at": 4102444800}, "seven_day": {"used_percentage": 50, "resets_at": 4102448400}}}`, time.Now().Unix())
				if err := os.WriteFile(filepath.Join(dir, "rate-limits.json"), []byte(doc), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if c.line != "" {
				name := node.Session(t, fx.Message("hello"))
				node.MustOp(t, "wait", name, "--timeout", "15s")
			}
			for round := 0; ; round++ {
				var doc struct {
					Tools []struct {
						Tool    string `json:"tool"`
						TakenAt int64  `json:"taken_at"`
						Windows []struct {
							Name     string  `json:"name"`
							Label    string  `json:"label"`
							Used     float64 `json:"used"`
							ResetsAt int64   `json:"resets_at"`
						} `json:"windows"`
					} `json:"tools"`
				}
				r := node.MustOpJSON(t, &doc, "usage", "--json")
				var raw struct {
					Tools []map[string]any `json:"tools"`
				}
				r.JSON(t, &raw)
				got := map[string]float64{}
				for _, tool := range doc.Tools {
					if tool.Tool == "claude" {
						if d := time.Since(time.Unix(tool.TakenAt, 0)); tool.TakenAt == 0 || d > time.Minute || d < -time.Minute {
							t.Fatalf("claude taken_at %d unset or not recent: %s", tool.TakenAt, r.Stdout)
						}
						for _, w := range tool.Windows {
							got[w.Name] = w.Used
							if want, ok := c.resets[w.Name]; ok && w.ResetsAt != want {
								t.Fatalf("claude window %s resets_at %d, want %d: %s", w.Name, w.ResetsAt, want, r.Stdout)
							}
							if want := windowLabels[w.Name]; w.Label != want {
								t.Fatalf("claude window %s label %q, want %q: %s", w.Name, w.Label, want, r.Stdout)
							}
						}
					}
				}
				for _, tool := range raw.Tools {
					if tool["tool"] == "claude" {
						if v, ok := tool["stale"]; ok {
							t.Fatalf("claude has stale key %v after a fresh event: %s", v, r.Stdout)
						}
					}
				}
				if len(got) != len(c.want) {
					t.Fatalf("claude windows %v, want %v: %s", got, c.want, r.Stdout)
				}
				for k, v := range c.want {
					if got[k] != v {
						t.Fatalf("claude window %s used %v, want %v: %s", k, got[k], v, r.Stdout)
					}
				}
				if !c.restart || round == 1 {
					break
				}
				node.MustOp(t, "node", "down")
				node.MustOpEnv(t, env, "node", "up")
			}
			if _, err := os.Stat(calls); c.line != "" && c.usage != "" && err == nil {
				t.Fatalf("claude -p /usage ran while fresh events covered both windows")
			}
		})
	}
}

// evidence: a chief node with no local claude session showed no claude windows while claude workers ran on peer nodes.
func TestClaudeRateLimitRelay(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	reg := t.TempDir()
	chief := f.StartNode(t, "usage-rc", fx.NoJoin(), fx.Env("OP_USAGE_POLL", "on"))
	chief.MustOp(t, "node", "join", "--loop", reg, "--name", chief.Name)
	chief.StartChief(t)
	worker := f.StartNode(t, "usage-rw", fx.NoJoin(), fx.ContainerNode(t), fx.Env("OP_USAGE_POLL", "on"), fx.Env("STANDIN_RATE_LIMIT", unifiedEvent))
	worker.MustOp(t, "node", "join", "--loop", reg, "--name", worker.Name, "--tag", "tag:op-worker")

	name := worker.Session(t, fx.Message("hello"))
	worker.MustOp(t, "wait", name, "--timeout", "15s")
	want := map[string]float64{"five_hour": 10, "seven_day": 79}
	fx.Eventually(t, 30*time.Second, func() bool {
		r := chief.Op(t, "usage", "--json")
		var doc struct {
			Tools []struct {
				Tool    string `json:"tool"`
				Windows []struct {
					Name string  `json:"name"`
					Used float64 `json:"used"`
				} `json:"windows"`
			} `json:"tools"`
		}
		if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &doc) != nil {
			return false
		}
		for _, tool := range doc.Tools {
			if tool.Tool != "claude" || len(tool.Windows) != len(want) {
				continue
			}
			for _, w := range tool.Windows {
				if want[w.Name] != w.Used {
					return false
				}
			}
			return true
		}
		return false
	})
	b, err := os.ReadFile(filepath.Join(chief.Home, ".op", "usage-observed.json"))
	var saved map[string]struct {
		Windows []struct {
			Window string
			Used   float64
		}
	}
	if err != nil || json.Unmarshal(b, &saved) != nil {
		t.Fatalf("chief's saved usage: %v: %s", err, b)
	}
	for _, w := range saved["claude-stream-json"].Windows {
		if want[w.Window] == w.Used {
			delete(want, w.Window)
		}
	}
	if len(want) != 0 {
		t.Fatalf("chief's saved usage lacks the relayed windows %v: %s", want, b)
	}
}
