package topic

// verb: topic members
// owns: internal/cli/topic/members.go, internal/session/topic_members.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// TestTopicMembersOK: a bound worker lists the topic's members, and so does the PM, which lists itself too.
func TestTopicMembersOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	rec := newTopic(t, op1, fx.Name(t, "topic"))
	w := op1.Session(t, fx.Flags("--topic", rec.ID))
	peer := op1.Session(t, fx.Flags("--topic", rec.ID))
	pm := show(t, op1, rec.ID).Lead
	if pm == "" {
		t.Fatalf("topic %s has no lead", rec.ID)
	}
	op1.WaitState(t, pm, "idle")
	for _, c := range []struct {
		caller string
		want   []string
	}{
		{w, []string{w, peer}},
		{pm, []string{pm, w}},
	} {
		r := op1.AsWorker(t, c.caller, "topic", "members", "--json")
		if r.Exit != 0 {
			t.Fatalf("topic members as %s: exit %d: %s%s", c.caller, r.Exit, r.Stdout, r.Stderr)
		}
		var doc struct {
			Members []struct {
				Target string `json:"target"`
			} `json:"members"`
		}
		r.JSON(t, &doc)
		seen := map[string]bool{}
		for _, m := range doc.Members {
			seen[m.Target] = true
		}
		for _, want := range c.want {
			if !seen["local/"+want] {
				t.Fatalf("%s is not a member (as %s): %s", want, c.caller, r.Stdout)
			}
		}
	}
}
