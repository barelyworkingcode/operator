// feature: B19
// cli: start, send, peek, wait

package pane

import (
	"encoding/json"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// peekCount is how many of the operator's own lines ("> " in peek) hold text; the stand-in's echo is the model and is not counted.
func peekCount(t *testing.T, node *fx.Node, name, text string) int {
	t.Helper()
	r := node.Op(t, "peek", name, "-n", "200", "--json")
	if r.Exit != 0 {
		t.Fatalf("peek: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct{ Lines []string }
	r.JSON(t, &doc)
	n := 0
	for _, l := range doc.Lines {
		if strings.HasPrefix(l, "> ") && strings.Contains(l, text) {
			n++
		}
	}
	return n
}

// TestSendFromPage: a line typed and sent shows at once as a pending (italic) bubble, merges into the one transcript bubble when the node
// echoes it, and reaches the session exactly once. The reply is never asserted.
func TestSendFromPage(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		tab, pane := openPane(t, v, op1, name)

		text := "page-send-" + strings.ReplaceAll(name, "/", "-")
		box := pane + ` textarea[name="message"]`
		tab.WaitSel(t, box+":not([disabled])")
		tab.Fill(t, box, text)
		tab.Tap(t, pane+` form.compose button[type="submit"]`)

		// pending, then merged: the pending bubble leaves and exactly one transcript bubble holds the text
		tab.Wait(t, `(a) => { const m=[...document.querySelectorAll(a.p+" .msg.op")].filter(x=>x.textContent.includes(a.t));
			return m.length===1 && !m[0].classList.contains("pending") }`, map[string]string{"p": pane, "t": text})
		if n := tab.Count(t, pane+" .msg.op.pending"); n != 0 {
			t.Fatalf("%d pending bubbles remain after the echo", n)
		}
		if got := peekCount(t, op1, name, text); got != 1 {
			t.Fatalf("peek holds the line %d times, want once", got)
		}
	})
}

func jsq(s string) string { b, _ := json.Marshal(s); return string(b) }
