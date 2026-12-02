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
	r := op1.Op(t, "topic", "ls", "--json")
	if r.Exit != 0 {
		t.Fatalf("topic ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Topics []record `json:"topics"`
	}
	r.JSON(t, &doc)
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
