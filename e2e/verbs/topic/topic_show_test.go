package topic

// verb: topic show
// owns: internal/cli/topic/topic.go, internal/session/topic_handlers.go, internal/session/topic_resolve.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestTopicShowOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	rec := newTopic(t, op1, fx.Name(t, "topic"))
	r := op1.Op(t, "topic", "show", rec.ID, "--json")
	if r.Exit != 0 {
		t.Fatalf("topic show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var got record
	r.JSON(t, &got)
	if got.ID != rec.ID || got.Title != rec.Title {
		t.Fatalf("showed %+v, made %+v", got, rec)
	}
}
