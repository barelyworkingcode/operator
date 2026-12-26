// Package snapshot holds the verb test of internal/cli/snapshot.
package snapshot

// verb: snapshot
// owns: internal/cli/snapshot/, internal/session/snapshot.go

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type snapDoc struct {
	Goals []struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	} `json:"goals"`
	Sessions []struct {
		Name  string `json:"name"`
		State string `json:"state"`
		Inbox *int   `json:"inbox"`
	} `json:"sessions"`
	Topics    []any `json:"topics"`
	Questions []struct {
		Session string `json:"session"`
		ID      string `json:"id"`
	} `json:"questions"`
	ElapsedMS *int64 `json:"elapsed_ms"`
}

func TestSnapshotOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "snap", fx.NoJoin())
	var empty snapDoc
	n.MustOpJSON(t, &empty, "snapshot", "--json")
	if empty.Goals == nil || empty.Sessions == nil || empty.Topics == nil || empty.Questions == nil ||
		len(empty.Goals)+len(empty.Sessions)+len(empty.Topics)+len(empty.Questions) != 0 {
		t.Fatalf("empty snapshot: %+v", empty)
	}
	if empty.ElapsedMS == nil || *empty.ElapsedMS >= 50 {
		t.Fatalf("elapsed_ms: %v, want under 50", empty.ElapsedMS)
	}

	n.MustOp(t, "goal", "add", "Review PRs")
	name := n.Session(t)
	n.MustOp(t, "send", name, "standin sh "+"'"+strings.ReplaceAll(fx.Bin("op"), "'", `'\''`)+"'"+" ask which-way")
	if r := n.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 8 {
		t.Fatalf("wait: exit %d, want 8: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc snapDoc
	n.MustOpJSON(t, &doc, "snapshot", "--json")
	if len(doc.Goals) != 1 || doc.Goals[0].ID != "g-1" || doc.Goals[0].Text != "Review PRs" {
		t.Fatalf("goals: %+v", doc.Goals)
	}
	if len(doc.Sessions) != 1 || doc.Sessions[0].Name != name || doc.Sessions[0].State != "needs-you" ||
		doc.Sessions[0].Inbox == nil || *doc.Sessions[0].Inbox != 0 {
		t.Fatalf("sessions: %+v", doc.Sessions)
	}
	if len(doc.Questions) != 1 || doc.Questions[0].Session != name || !strings.HasPrefix(doc.Questions[0].ID, "q-") {
		t.Fatalf("questions: %+v", doc.Questions)
	}
	out := n.MustOp(t, "snapshot").Stdout
	for _, h := range []string{"goals: 1", "sessions: 1", "topics: 0", "questions: 1"} {
		if !strings.Contains(out, h) {
			t.Fatalf("text lacks %q: %q", h, out)
		}
	}
}
