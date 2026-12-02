// feature: B12
// cli: topic new, topic show, topic done, topic reopen

package shell

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestTopicLifecycle: Mark done closes an open topic and its row moves under Closed; the closed row opens its PM read-only (no Reopen button) and Resume there
// reopens the topic, so the row returns to the open list. The page offers both on this node's topics only.
func TestTopicLifecycle(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		id := newTopic(t, op1, fx.Name(t, "topic"))
		open := `.nodes .trow[data-topic="` + id + `"]:not(.tclosed)`
		closed := `.nodes .tclosed[data-topic="` + id + `"]`

		tab := v.Open(t)
		tab.Tap(t, `.treesw [data-mode="topic"]`)
		tab.WaitSel(t, open)
		// Mark done sits in the expanded row, behind the status light
		tab.Tap(t, open+` [data-act="tree-toggle"]`)
		tab.WaitSel(t, open+` [data-act="tree-done"]`)
		tab.Tap(t, open+` [data-act="tree-done"]`)
		// a topic with a running PM or worker asks first; the arm stays until the second tap, which sends
		if tab.Count(t, open+` [data-act="tree-done"][data-armed]`) > 0 {
			tab.Tap(t, open+` [data-act="tree-done"]`)
		}
		fx.Eventually(t, 30e9, func() bool { return showTopic(t, op1, id).Status == "done" })
		tab.Wait(t, `(sel) => !document.querySelector(sel)`, open)

		// the Closed group is folded by default; the row sits in its This week group
		tab.WaitSel(t, `.nodes .treeclosed`)
		if tab.Count(t, `.nodes .treeclosed .tcaret[aria-expanded="true"]`) == 0 {
			tab.Tap(t, `.nodes .treeclosed .tcaret`)
		}
		tab.WaitSel(t, closed)

		if n := tab.Count(t, closed+` [data-act="tree-reopen"]`); n != 0 {
			t.Fatalf("closed row has %d Reopen buttons, want none", n)
		}

		// the row title opens the PM read-only; Resume there reopens the topic
		lead := showTopic(t, op1, id).Lead
		lead = lead[strings.LastIndex(lead, "/")+1:]
		pane := `.pane[data-id$="/` + lead + `"]`
		tab.Tap(t, closed+` [data-act="tree-open"]`)
		resume := pane + ` [data-act="resume"]`
		tab.WaitSel(t, resume)
		var ph string
		tab.Eval(t, "document.querySelector(`"+pane+" textarea`).placeholder", &ph)
		if ph != "Resume the session to send" {
			t.Fatalf("composer placeholder = %q, want the resume prompt", ph)
		}
		tab.Tap(t, resume)
		fx.Eventually(t, 30e9, func() bool { return showTopic(t, op1, id).Status == "open" })
		op1.WaitState(t, lead, "idle")
		tab.WaitSel(t, pane)
		tab.Wait(t, `(sel) => !document.querySelector(sel)`, resume)
		if v.Touch {
			tab.Tap(t, "#crumbs .back")
		}
		tab.WaitSel(t, open)
		tab.Wait(t, `(sel) => !document.querySelector(sel)`, closed)
	})
}
