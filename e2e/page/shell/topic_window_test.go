// feature: B14
// cli: topic new, topic show, topic log, peek, send, wait

package shell

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// logHas is whether the page's transcript for one session shows the text.
const logHas = `([sid, text]) => { const f = document.querySelector('form.compose[data-sid="' + sid + '"]'); const c = f && f.closest(".chat"); const l = c && c.querySelector(".log"); return !!l && l.textContent.includes(text); }`

// send types text in the compose box of one session and presses Enter.
func send(t *testing.T, tab *page.Tab, sid, text string) {
	t.Helper()
	box := `form.compose[data-sid="` + sid + `"] textarea[name=message]`
	tab.WaitSel(t, box)
	tab.Fill(t, box, text)
	tab.Press(t, box, "Enter")
}

// TestTopicWindow: tapping a topic opens its lead in the worker window; a line typed there reaches the lead and the topic log and not the
// chief, and a line then typed in the chief's window reaches the chief and not the lead. The page has no aggregate topic log view (its
// help says the history stays in `op topic log <id>`), so the page's side of the log is the lead's own transcript showing the line.
func TestTopicWindow(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		id := newTopic(t, op1, fx.Name(t, "topic"))
		lead := showTopic(t, op1, id).Lead
		if lead == "" {
			t.Fatalf("topic %s has no lead", id)
		}
		op1.WaitState(t, lead, "idle")
		var sid struct{ Local string }
		sid.Local = hostName(t, op1)
		leadID, chiefID := sid.Local+"/"+lead, sid.Local+"/chief"
		toLead, toChief := fx.Name(t, "to-lead"), fx.Name(t, "to-chief")

		tab := v.Open(t)
		tab.Tap(t, `.treesw [data-mode="topic"]`)
		row := `.nodes .trow[data-topic="` + id + `"] .tn`
		tab.WaitSel(t, row)
		tab.Tap(t, row)
		send(t, tab, leadID, toLead)

		fx.Eventually(t, 30e9, func() bool { return strings.Contains(op1.Op(t, "peek", lead, "-n", "50").Stdout, toLead) })
		if got := op1.Op(t, "peek", "chief", "-n", "200").Stdout; strings.Contains(got, toLead) {
			t.Fatalf("the line typed in the topic window reached the chief")
		}
		fx.Eventually(t, 30e9, func() bool { return strings.Contains(op1.Op(t, "topic", "log", id).Stdout, toLead) })
		tab.Wait(t, logHas, []any{leadID, toLead})

		// on the phone a zoomed pane hides the tree; ‹ Sessions returns to it
		if tab.Count(t, `#crumbs .back`) > 0 {
			tab.Tap(t, `#crumbs .back`)
		}
		tab.Tap(t, `.treesw [data-mode="node"]`)
		chiefRow := `.nodes .srow[data-sid="` + chiefID + `"]`
		tab.WaitSel(t, chiefRow)
		tab.Tap(t, chiefRow)
		send(t, tab, chiefID, toChief)
		fx.Eventually(t, 30e9, func() bool { return strings.Contains(op1.Op(t, "peek", "chief", "-n", "50").Stdout, toChief) })
		if got := op1.Op(t, "peek", lead, "-n", "200").Stdout; strings.Contains(got, toChief) {
			t.Fatalf("the line typed in the chief's window reached the lead")
		}
	})
}

func hostName(t *testing.T, n *fx.Node) string {
	t.Helper()
	var d struct{ Hosts []struct{ Name, Kind string } }
	n.Op(t, "node", "ls", "--json").JSON(t, &d)
	for _, h := range d.Hosts {
		if h.Kind == "local" {
			return h.Name
		}
	}
	t.Fatalf("no local host in op node ls")
	return ""
}
