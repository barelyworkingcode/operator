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
	r := n.Op(t, "questions", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("questions: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc questionDoc
	r.JSON(t, &doc)
	return doc
}

func TestAnswerOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	ask(t, op1, name)
	if r := op1.Op(t, "answer", name, "latest", "yes"); r.Exit != 0 {
		t.Fatalf("answer: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	doc := questions(t, op1, name)
	if len(doc.Questions) != 1 || doc.Questions[0].State != "answered" {
		t.Fatalf("question not answered: %+v", doc.Questions)
	}

	if r := op1.AsWorker(t, name, "ask", "second-"+name+"?", "--no-forward"); r.Exit != 0 {
		t.Fatalf("second ask: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r := op1.Op(t, "answer", name, "latest", "--dismiss", "--json")
	if r.Exit != 0 {
		t.Fatalf("dismiss: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var out struct {
		Outcome   string `json:"outcome"`
		MessageID string `json:"message_id"`
	}
	r.JSON(t, &out)
	if out.Outcome != "dismissed" || out.MessageID == "" {
		t.Fatalf("dismiss result: %+v", out)
	}
}
