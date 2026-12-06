package answer

// verb: answer
// owns: internal/cli/answer/, internal/session/answer.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type questionDoc struct {
	Questions []struct {
		ID    string `json:"id"`
		State string `json:"state"`
	} `json:"questions"`
}

func questions(t *testing.T, n *fx.Node, name string) questionDoc {
	t.Helper()
	var doc questionDoc
	n.MustOpJSON(t, &doc, "questions", name, "--json")
	return doc
}

func TestAnswerOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	ask(t, op1, name)
	op1.MustOp(t, "answer", name, "latest", "yes")
	doc := questions(t, op1, name)
	if len(doc.Questions) != 1 || doc.Questions[0].State != "answered" {
		t.Fatalf("question not answered: %+v", doc.Questions)
	}

	op1.MustAsWorker(t, name, "ask", "second-"+name+"?", "--no-forward")
	var out struct {
		Outcome   string `json:"outcome"`
		MessageID string `json:"message_id"`
	}
	op1.MustOpJSON(t, &out, "answer", name, "latest", "--dismiss", "--json")
	if out.Outcome != "dismissed" || out.MessageID == "" {
		t.Fatalf("dismiss result: %+v", out)
	}
}
