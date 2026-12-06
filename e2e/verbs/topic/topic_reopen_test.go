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
	op1.MustOp(t, "topic", "done", rec.ID)
	op1.MustOp(t, "topic", "reopen", rec.ID)
	if got := show(t, op1, rec.ID); got.Status != "open" {
		t.Fatalf("status %q", got.Status)
	}
}
