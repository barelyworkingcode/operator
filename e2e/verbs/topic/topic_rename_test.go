package topic

// verb: topic rename
// owns: internal/cli/topic/topic.go, internal/session/topic_handlers.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestTopicRenameOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	rec := newTopic(t, op1, fx.Name(t, "topic"))
	title := fx.Name(t, "renamed")
	if r := op1.Op(t, "topic", "rename", rec.ID, title); r.Exit != 0 {
		t.Fatalf("topic rename: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := show(t, op1, rec.ID); got.Title != title {
		t.Fatalf("title %q, want %q", got.Title, title)
	}
}
