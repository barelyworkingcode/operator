package topic

// verb: topic log
// owns: internal/cli/topic/log.go, internal/session/topic_log.go

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestTopicLogOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	rec := newTopic(t, op1, fx.Name(t, "topic"))
	pm := show(t, op1, rec.ID).Lead
	if pm == "" {
		t.Fatalf("topic %s has no lead", rec.ID)
	}
	op1.WaitState(t, pm, "idle")
	text := fx.Name(t, "log-line")
	op1.MustOp(t, "send", pm, text)
	mark := fx.Name(t, "big")
	for i := 0; i < 3; i++ {
		big := mark + strconv.Itoa(i) + strings.Repeat("x", 400<<10)
		op1.MustOpStdin(t, big, "send", pm, "-")
	}
	fx.Eventually(t, 60e9, func() bool {
		r := op1.Op(t, "topic", "log", rec.ID, "--json")
		if r.Exit != 0 || !strings.Contains(r.Stdout, text) {
			return false
		}
		sent := 0
		for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
			var obj map[string]any
			if json.Unmarshal([]byte(line), &obj) != nil {
				t.Fatalf("topic log --json line is not an object: %q", line)
			}
			if obj["kind"] == "message" && obj["from"] == "operator" && strings.Contains(line, mark) {
				sent++
			}
		}
		return sent == 3
	})
}
