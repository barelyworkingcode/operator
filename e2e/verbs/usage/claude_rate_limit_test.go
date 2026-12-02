package usage

// verb: usage
// owns: internal/adapter/claude.go, internal/adapter/claude_limits.go, internal/usage/, internal/session/turn.go

import (
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

const (
	topLevelEvent = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":4102444800,"rateLimitType":"five_hour","utilization":0.42,"isUsingOverage":false}}`
	unifiedEvent  = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","rateLimitType":"seven_day","utilization":0.79,"unifiedWindows":{"five_hour":{"utilization":0.1,"resetsAt":4102444800,"status":"allowed"},"seven_day":{"utilization":0.79,"resetsAt":4102448400,"status":"allowed_warning","surpassedThreshold":0.75}}}}`
)

var windowLabels = map[string]string{"five_hour": "5 hr", "seven_day": "7 day"}

// evidence: claude 2.1.330 on the chief node writes rate_limit_event lines (top-level fields and unifiedWindows) in its stream-json turns.
func TestClaudeRateLimitEvent(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	cases := []struct {
		name string
		line string
		want map[string]float64
	}{
		{"top-level", topLevelEvent, map[string]float64{"five_hour": 42}},
		{"unified", unifiedEvent, map[string]float64{"five_hour": 10, "seven_day": 79}},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			node := f.StartNode(t, "usage-rl", fx.Env("OP_USAGE_POLL", "on"), fx.Env("STANDIN_RATE_LIMIT", c.line))
			name := node.Session(t, fx.Message("hello"))
			if r := node.Op(t, "wait", name, "--timeout", "15s"); r.Exit != 0 {
				t.Fatalf("wait %s: exit %d: %s%s", name, r.Exit, r.Stdout, r.Stderr)
			}
			var doc struct {
				Tools []struct {
					Tool    string `json:"tool"`
					TakenAt int64  `json:"taken_at"`
					Windows []struct {
						Name  string  `json:"name"`
						Label string  `json:"label"`
						Used  float64 `json:"used"`
					} `json:"windows"`
				} `json:"tools"`
			}
			r := node.Op(t, "usage", "--json")
			if r.Exit != 0 {
				t.Fatalf("usage: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
			r.JSON(t, &doc)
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
		})
	}
}
