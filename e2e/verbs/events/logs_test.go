package events

// verb: logs
// owns: internal/cli/events/follow.go, internal/session/logs.go

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestLogsOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	brief, msg := "BRIEFMARK"+fx.Name(t, "b"), "SENDMARK"+fx.Name(t, "s")
	name := op1.Session(t, fx.Message(brief))
	if r := op1.Op(t, "send", name, msg); r.Exit != 0 {
		t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var out string
	fx.Eventually(t, 15*time.Second, func() bool {
		r := op1.Op(t, "logs", name, "--json")
		if r.Exit != 0 {
			return false
		}
		var doc struct {
			Lines []struct {
				Op string `json:"op"`
			} `json:"lines"`
		}
		if json.Unmarshal([]byte(r.Stdout), &doc) != nil {
			return false
		}
		out = r.Stdout
		sends := 0
		for _, l := range doc.Lines {
			if l.Op == "session.send" {
				sends++
			}
		}
		return sends >= 2
	})
	for _, m := range []string{brief, msg} {
		if strings.Contains(out, m) {
			t.Fatalf("the log of %s holds message text %q: %s", name, m, out)
		}
	}
	r := op1.Op(t, "logs", name, "--event", "session", "--json")
	if r.Exit != 0 {
		t.Fatalf("logs: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Lines []json.RawMessage `json:"lines"`
	}
	r.JSON(t, &doc)
	if len(doc.Lines) == 0 {
		t.Fatalf("no log lines for %s: %s", name, r.Stdout)
	}
	for _, l := range doc.Lines {
		var line struct {
			Op string `json:"op"`
		}
		if err := json.Unmarshal(l, &line); err != nil || (line.Op != "session" && !strings.HasPrefix(line.Op, "session.")) {
			t.Fatalf("line %s is not a session line", l)
		}
	}
}
