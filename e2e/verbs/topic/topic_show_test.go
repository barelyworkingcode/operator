package topic

// verb: topic show
// owns: internal/cli/topic/topic.go, internal/session/topic_handlers.go, internal/session/topic_chief.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestTopicShowOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	rec := newTopic(t, op1, fx.Name(t, "topic"))
	var got record
	op1.MustOpJSON(t, &got, "topic", "show", rec.ID, "--json")
	if got.ID != rec.ID || got.Title != rec.Title {
		t.Fatalf("showed %+v, made %+v", got, rec)
	}
}
