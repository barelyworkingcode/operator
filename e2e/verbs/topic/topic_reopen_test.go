package topic

// verb: topic reopen
// owns: internal/cli/topic/topic.go, internal/session/topic_handlers.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestTopicReopenOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	rec := newTopic(t, op1, fx.Name(t, "topic"))
	if r := op1.Op(t, "topic", "done", rec.ID); r.Exit != 0 {
		t.Fatalf("topic done: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "topic", "reopen", rec.ID); r.Exit != 0 {
		t.Fatalf("topic reopen: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := show(t, op1, rec.ID); got.Status != "open" {
		t.Fatalf("status %q", got.Status)
	}
}
