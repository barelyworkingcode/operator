// feature: B07
// cli: ask, questions, answer, ps

package shell

import (
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// nyRows is the Needs you rows naming one session, as their texts. The strip also holds other tests' items, so a test reads only its own.
const nyRows = `(name) => [...document.querySelectorAll(".needsyou .nyrow")].filter(r => r.textContent.includes(name)).map(r => r.querySelector(".nyline").textContent)`

type questionDoc struct {
	Questions []struct {
		ID, State, Question string
	}
}

func questionsOf(t *testing.T, n *fx.Node, name string) questionDoc {
	t.Helper()
	var d questionDoc
	n.Op(t, "questions", name, "--json").JSON(t, &d)
	return d
}

// TestNeedsYou: a session's questions are one line each in the strip, each with one action naming the session; answering one removes
// its line; the × on a line really closes that question (op questions says dismissed, the other stays pending).
func TestNeedsYou(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		// op ask run as the worker is what the stand-in's `standin ask` runs; the session reaches needs-you the same way.
		answered, dismissed := op1.Session(t), op1.Session(t)
		qa, qd1, qd2 := "which-way-"+answered+"?", "first-"+dismissed+"?", "second-"+dismissed+"?"
		for _, a := range [][2]string{{answered, qa}, {dismissed, qd1}, {dismissed, qd2}} {
			if r := op1.AsWorker(t, a[0], "ask", a[1], "--no-forward"); r.Exit != 0 {
				t.Fatalf("ask: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
			op1.WaitState(t, a[0], "needs-you")
		}
		if d := questionsOf(t, op1, answered); len(d.Questions) != 1 || d.Questions[0].State != "pending" || d.Questions[0].Question != qa {
			t.Fatalf("op questions %s: %+v", answered, d.Questions)
		}
		dd := questionsOf(t, op1, dismissed)
		if len(dd.Questions) != 2 || dd.Questions[0].State != "pending" || dd.Questions[1].State != "pending" {
			t.Fatalf("op questions %s: %+v", dismissed, dd.Questions)
		}
		var ps struct {
			Sessions []struct {
				Name      string
				Questions []struct{ ID string }
			}
		}
		op1.Op(t, "ps", "local", "--json").JSON(t, &ps)
		for _, s := range ps.Sessions {
			if s.Name == dismissed && len(s.Questions) != 2 {
				t.Fatalf("ps questions of %s: %+v", dismissed, s.Questions)
			}
		}

		tab := v.Open(t)
		for name, want := range map[string]int{answered: 1, dismissed: 2} {
			tab.Wait(t, `([f, name, n]) => (`+nyRows+`)(name).length === n`, []any{"", name, want})
		}
		var lines []string
		tab.Eval(t, `(`+nyRows+`)(`+jsonArgs(answered)[1:len(jsonArgs(answered))-1]+`)`, &lines)
		if len(lines) != 1 || !strings.HasPrefix(lines[0], "Answer ") || !strings.HasSuffix(lines[0], ": "+qa) {
			t.Fatalf("strip lines for %s: %q", answered, lines)
		}

		if r := op1.Op(t, "answer", answered, "latest", "yes"); r.Exit != 0 {
			t.Fatalf("answer: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		tab.Wait(t, `(name) => (`+nyRows+`)(name).length === 0`, answered)
		if n := tab.Count(t, `.needsyou .nyrow:has-text("`+dismissed+`")`); n != 2 {
			t.Fatalf("answering %s moved %d lines of %s", answered, n, dismissed)
		}

		gone, kept := dd.Questions[0].ID, dd.Questions[1].ID
		tab.Tap(t, `.needsyou .nyrow[data-qid="`+gone+`"]:has-text("`+dismissed+`") .nyx`)
		tab.Wait(t, `(name) => (`+nyRows+`)(name).length === 1`, dismissed)
		fx.Eventually(t, 15*time.Second, func() bool {
			d := questionsOf(t, op1, dismissed)
			return len(d.Questions) == 2 && d.Questions[0].ID == gone && d.Questions[0].State == "dismissed" && d.Questions[1].ID == kept && d.Questions[1].State == "pending"
		})
	})
}
