// Package answer holds the verb tests of internal/cli/answer (questions, answer).
package answer

// verb: questions
// owns: internal/cli/answer/, internal/session/questions.go

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// ask (no STANDIN_OP in the box, so the stand-in runs op itself) makes the session ask one question and returns once it needs you.
func ask(t *testing.T, n *fx.Node, name string) {
	t.Helper()
	if r := n.Op(t, "send", name, "standin sh "+"'"+strings.ReplaceAll(fx.Bin("op"), "'", `'\''`)+"'"+" ask which-way"); r.Exit != 0 {
		t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 8 {
		t.Fatalf("wait: exit %d, want 8: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

func TestQuestionsOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	ask(t, op1, name)
	r := op1.Op(t, "questions", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("questions: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Questions []struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"questions"`
	}
	r.JSON(t, &doc)
	if len(doc.Questions) != 1 || !strings.HasPrefix(doc.Questions[0].ID, "q-") {
		t.Fatalf("questions: %+v", doc.Questions)
	}
	if r := op1.Op(t, "answer", name, "latest", "yes"); r.Exit != 0 {
		t.Fatalf("answer: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var closed struct {
		Questions []struct {
			State    string `json:"state"`
			ClosedBy string `json:"closed_by"`
		} `json:"questions"`
	}
	op1.Op(t, "questions", name, "--json").JSON(t, &closed)
	if len(closed.Questions) != 1 || closed.Questions[0].State != "answered" || closed.Questions[0].ClosedBy != "owner" {
		t.Fatalf("closed question: %+v", closed.Questions)
	}
}
