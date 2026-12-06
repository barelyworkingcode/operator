package self

// verb: ask
// owns: internal/cli/self/chief_ask.go, internal/cli/self/self.go, internal/session/self.go

import (
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type questionList struct {
	Questions []struct {
		ID    string `json:"id"`
		State string `json:"state"`
		To    string `json:"to"`
	} `json:"questions"`
}

func questions(t *testing.T, n *fx.Node, name string) questionList {
	t.Helper()
	var doc questionList
	n.MustOpJSON(t, &doc, "questions", name, "--json")
	return doc
}

func TestAskOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	op1.MustAsWorker(t, name, "ask", "which-way?", "--no-forward")
	doc := questions(t, op1, name)
	if len(doc.Questions) != 1 || doc.Questions[0].State != "pending" {
		t.Fatalf("questions: %+v", doc.Questions)
	}

	// A plain ask and an ask --to chief reach the live chief as a notice that names the asker and the question.
	for _, args := range [][]string{{"ask", "plain-" + name + "?"}, {"ask", "viachief-" + name + "?", "--to", "chief"}} {
		op1.MustAsWorker(t, name, args...)
	}
	doc = questions(t, op1, name)
	if len(doc.Questions) != 3 {
		t.Fatalf("questions: %+v", doc.Questions)
	}
	for _, q := range doc.Questions[1:] {
		if q.To != "chief" || !strings.HasPrefix(q.ID, "q-") {
			t.Fatalf("a noticed question has no target: %+v", q)
		}
		fx.Eventually(t, 15*time.Second, func() bool {
			p := op1.Op(t, "peek", "chief", "-n", "200")
			return strings.Contains(p.Stdout, "notice: question") && strings.Contains(p.Stdout, name+" asked "+q.ID)
		})
	}
}
