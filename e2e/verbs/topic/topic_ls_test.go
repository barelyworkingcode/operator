package topic

// verb: topic ls
// owns: internal/cli/topic/topic.go, internal/session/topic_handlers.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestTopicLsOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	rec := newTopic(t, op1, fx.Name(t, "topic"))
	var doc struct {
		Topics []record `json:"topics"`
	}
	r := op1.MustOpJSON(t, &doc, "topic", "ls", "--json")
	for _, x := range doc.Topics {
		if x.ID == rec.ID {
			if x.Title != rec.Title {
				t.Fatalf("listed %+v, made %+v", x, rec)
			}
			return
		}
	}
	t.Fatalf("topic %s is not listed: %s", rec.ID, r.Stdout)
}
