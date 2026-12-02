package topic

// verb: topic audit
// owns: internal/cli/topic/audit.go, internal/session/topic_audit.go, internal/topic/audit.go

import (
	"encoding/json"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestTopicAuditOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	rec := newTopic(t, op1, fx.Name(t, "topic"))
	const secret = "audit-secret-text"
	w := op1.Session(t, fx.Flags("--topic", rec.ID), fx.Message(secret))
	r := op1.Op(t, "topic", "audit", rec.ID, "--json")
	if r.Exit != 0 {
		t.Fatalf("topic audit: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if strings.Contains(r.Stdout, secret) {
		t.Fatalf("audit holds message text: %s", r.Stdout)
	}
	found := false
	for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
		var row struct {
			Action string `json:"action"`
			Target string `json:"target"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("row is not json: %s", line)
		}
		if row.Action == "start" && strings.HasSuffix(row.Target, "/"+w) {
			found = true
		}
	}
	if !found {
		t.Fatalf("no start row for %s: %s", w, r.Stdout)
	}
}
