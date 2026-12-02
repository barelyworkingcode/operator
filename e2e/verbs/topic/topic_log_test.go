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
	if r := op1.Op(t, "send", pm, text); r.Exit != 0 {
		t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	mark := fx.Name(t, "big")
	for i := 0; i < 3; i++ {
		big := mark + strconv.Itoa(i) + strings.Repeat("x", 400<<10)
		if r := op1.OpStdin(t, big, "send", pm, "-"); r.Exit != 0 {
			t.Fatalf("send big %d: exit %d: %s%s", i, r.Exit, r.Stdout, r.Stderr)
		}
	}
	fx.Eventually(t, 60e9, func() bool {
		r := op1.Op(t, "topic", "log", rec.ID, "--json")
		if r.Exit != 0 || !strings.Contains(r.Stdout, text) || strings.Count(r.Stdout, mark) != 3 {
			return false
		}
		for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
			var obj map[string]any
			if json.Unmarshal([]byte(line), &obj) != nil {
				t.Fatalf("topic log --json line is not an object: %q", line)
			}
		}
		return true
	})
}
