// feature: B18
// cli: ask, questions, answer, stop, resume, ps, tool add, tool rm, start, send, kill

package pane

import (
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestAnswerQuestion: the pinned bar lists the session's questions, oldest open; tapping a line opens that one. The recommendation
// button sends `answer` (op records the page's fixed answer text) and Dismiss closes a question for real. A question noticed to the
// chief also shows in the chief's bar, and answering it there closes it in both. The CLI's record is what is asserted, never the reply.
func TestAnswerQuestion(t *testing.T) {
	// The third ask notices the shared chief pane, so run views one at a time (docs/testing.md, Page tests and shared state)
	// and keep at most two WebKit contexts open at once.
	for _, v := range page.AllViews() {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			op1 := fx.Load(t).Node(0)
			name := op1.Session(t)
			op1.WaitState(t, name, "idle")
			op1.MustOp(t, "send", name, "standin sh "+fx.Bin("op")+" ask which-way --rec north")
			if r := op1.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 8 {
				t.Fatalf("wait: exit %d, want 8: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
			op1.MustAsWorker(t, name, "ask", "which-road-"+name+"?", "--rec", "south", "--no-forward")
			type qdoc struct {
				Questions []struct {
					ID, State, Recommendation, Answer string
				}
			}
			var before qdoc
			op1.MustOpJSON(t, &before, "questions", name, "--json")
			if len(before.Questions) != 2 || before.Questions[0].State != "pending" || before.Questions[0].Recommendation != "north" || before.Questions[1].Recommendation != "south" {
				t.Fatalf("questions before: %+v", before.Questions)
			}
			q1, q2 := before.Questions[0].ID, before.Questions[1].ID
			state := func(id string) string {
				var d qdoc
				op1.MustOpJSON(t, &d, "questions", name, "--json")
				for _, q := range d.Questions {
					if q.ID == id {
						return q.State
					}
				}
				return ""
			}
			item := func(pane, id string) string { return pane + ` .qbar .qitem[data-qid="` + id + `"]` }

			tab, pane := v.OpenPane(t, op1, name)
			tab.WaitSel(t, pane+` .qbar .qcount[data-count="2"]`)
			tab.WaitSel(t, item(pane, q1)+".open")
			// the question bar is a card directly above the message box: after the log, before the composer
			tab.Wait(t, `(p) => { const q = document.querySelector(p + " .qbar"), l = document.querySelector(p + " .log"), c = document.querySelector(p + " form.compose");
				return !!(q && l && c && (l.compareDocumentPosition(q) & 4) && (q.compareDocumentPosition(c) & 4)); }`, pane)
			if n := tab.Count(t, item(pane, q2)+".open"); n != 0 {
				t.Fatalf("the newer question is open by default")
			}
			tab.Tap(t, item(pane, q2)+" .qline")
			tab.WaitSel(t, item(pane, q2)+".open")
			if n := tab.Count(t, item(pane, q1)+".open"); n != 0 {
				t.Fatalf("two questions are open")
			}

			tab.Tap(t, item(pane, q2)+" .btn.primary")
			fx.Eventually(t, 30*time.Second, func() bool { return state(q2) == "answered" })
			var after qdoc
			op1.MustOpJSON(t, &after, "questions", name, "--json")
			if after.Questions[1].Answer != "Go with your recommendation." {
				t.Fatalf("answer text: %+v", after.Questions)
			}
			tab.WaitSel(t, item(pane, q1)+".open")
			tab.Tap(t, item(pane, q1)+` .btn[data-act="dismiss"]`)
			fx.Eventually(t, 30*time.Second, func() bool { return state(q1) == "dismissed" })
			tab.Wait(t, "(s) => !document.querySelector(s)", pane+" .qbar")

			// a third ask, with no --no-forward, is noticed to the chief: its bar borrows the item and an answer there closes it
			op1.MustAsWorker(t, name, "ask", "which-lane-"+name+"?", "--rec", "east")
			var third qdoc
			op1.MustOpJSON(t, &third, "questions", name, "--json")
			q3 := third.Questions[len(third.Questions)-1].ID
			ctab, cpane := v.OpenPane(t, op1, "chief")
			borrowed := item(cpane, q3)
			tab.WaitSel(t, item(pane, q3))
			ctab.WaitSel(t, borrowed+".open .qfrom")
			ctab.Tap(t, borrowed+" .btn.primary")
			fx.Eventually(t, 30*time.Second, func() bool { return state(q3) == "answered" })
			ctab.Wait(t, "(s) => !document.querySelector(s)", borrowed)
			tab.Wait(t, "(s) => !document.querySelector(s)", item(pane, q3))
			tab.Wait(t, `([q, n]) => ![...document.querySelectorAll(".needsyou .nyrow")].some(r => r.dataset.qid === q && r.textContent.includes(n))`, []any{q3, name})
			op1.MustOp(t, "wait", name, "--timeout", "30s")
		})
	}
}

// TestStopResume: End session in the pane stops the session (ps says exited); the ended pane shows no Resume button and its box reads
// "Reply to continue...", and a message sent there resumes it and arrives once.
func TestStopResume(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		tab, pane := v.OpenPane(t, op1, name)

		tab.Tap(t, menuRow(t, tab, pane, "end"))
		op1.WaitState(t, name, "exited")

		// the ended pane has no Resume button; a message typed in its box resumes it and arrives once
		box := pane + ` textarea[name="message"]`
		tab.WaitSel(t, box+`:not([disabled])[placeholder="Reply to continue..."]`)
		if n := tab.Count(t, pane+` [data-act="resume"]`); n != 0 {
			t.Fatalf("ended pane has %d Resume buttons, want none", n)
		}
		text := "after-end-" + strings.ReplaceAll(name, "/", "-")
		tab.Fill(t, box, text)
		tab.Tap(t, pane+` form.compose button[type="submit"]`)
		tab.Wait(t, `(a) => [...document.querySelectorAll(a.p+" .msg.op:not(.pending)")].some(x=>x.textContent.includes(a.t))`,
			map[string]string{"p": pane, "t": text})
		op1.WaitState(t, name, "idle")
		tab.WaitSel(t, box+`[placeholder="Message `+name[strings.LastIndex(name, "/")+1:]+`"]`)
		if got := peekCount(t, op1, name, text); got != 1 {
			t.Fatalf("peek holds the line %d times, want once", got)
		}
		tab.Close()

		tool := fx.Name(t, "agy")
		op1.AddTool(t, "local", tool, "--adapter", "agy", "--path", fx.Load(t).Standin)
		startAgy := func(prefix string) string {
			s := fx.Name(t, prefix)
			op1.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", s)
			t.Cleanup(func() { op1.Op(t, "kill", s) })
			op1.WaitState(t, s, "idle")
			return s
		}

		agyIdle := startAgy("agyi")
		itab, ipane := v.OpenPane(t, op1, agyIdle)
		itab.Tap(t, menuRow(t, itab, ipane, "end"))
		if row := op1.WaitState(t, agyIdle, "exited"); row.Reason != "stopped" {
			t.Fatalf("idle agy stop reason %q, want stopped", row.Reason)
		}
		itab.Wait(t, `(s) => [...document.querySelectorAll(s)].some(e => e.textContent.trim() === "stopped")`, ipane+" .entry.marker")
		if n := itab.Count(t, ipane+" .tool.fail"); n != 0 {
			t.Fatalf("idle agy stop rendered %d .tool.fail entries, want 0", n)
		}
		itab.Close()
		var psDoc struct {
			Sessions []struct {
				Name  string
				Turns int
			}
		}
		op1.MustOpJSON(t, &psDoc, "ps", "local", "--json")
		for _, s := range psDoc.Sessions {
			if s.Name == agyIdle && s.Turns != 0 {
				t.Fatalf("idle agy stop bumped turns to %d, want 0", s.Turns)
			}
		}

		agyBusy := startAgy("agyb")
		op1.Hold(t, agyBusy)
		op1.MustOp(t, "stop", agyBusy)
		op1.WaitState(t, agyBusy, "exited")
		btab, bpane := v.OpenPane(t, op1, agyBusy)
		btab.Wait(t, `(s) => [...document.querySelectorAll(s)].some(e => e.textContent.includes("interrupted"))`, bpane+" .tool.fail")
		if n := btab.Count(t, bpane+" .entry.marker"); n != 0 {
			t.Fatalf("busy agy stop rendered %d .entry.marker entries, want 0", n)
		}
	})
}
