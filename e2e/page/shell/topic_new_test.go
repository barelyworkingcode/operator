// feature: B13
// cli: topic ls, ps

package shell

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestTopicNew: + New topic with a title makes an open topic on the node with a lead session (the relay forces lead:true, so the test
// asserts the lead exists, not how. The PM is placed by lead_of, not bound to the topic, so op topic members (the worker view of its own
// bound topic) does not list it: the lead is read from topic show and op ps).
func TestTopicNew(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		title := fx.Name(t, "topic")

		tab := v.Open(t)
		// Escape in the title field closes the form and nothing else. The phone hides the tree while a pane is zoomed, so the tablet zooms
		// into the Nodes pane itself to keep the form reachable; on the phone the zoom stays the root and the check covers the form and the alert.
		if v.IsTablet() {
			tab.DblClick(t, `section.pane[data-kind="nodes"] .phead`)
			tab.Wait(t, `(_) => !document.getElementById("outBtn").disabled`, true)
		}
		tab.Tap(t, `.treesw [data-mode="topic"]`)
		tab.Tap(t, `.treesw [data-act="tree-topic-new"]`)
		tab.Eval(t, `(() => { document.querySelector(".treenew [role=alert]").textContent = "x"; return true })()`, new(bool))
		tab.Press(t, `.treenew input`, "Escape")
		tab.Wait(t, `(_) => document.querySelector(".treenew").hidden`, true)
		if v.IsTablet() {
			tab.Wait(t, `(_) => !document.getElementById("outBtn").disabled`, true)
		}
		tab.Tap(t, `.treesw [data-act="tree-topic-new"]`)
		tab.Wait(t, `(_) => document.querySelector(".treenew [role=alert]").textContent === ""`, true)
		tab.Fill(t, `.treenew input`, title)
		tab.Press(t, `.treenew input`, "Enter")

		var rec topicRec
		fx.Eventually(t, 30e9, func() bool {
			var ls struct{ Topics []topicRec }
			r := op1.Op(t, "topic", "ls", "--json")
			if r.Exit != 0 {
				t.Fatalf("topic ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
			r.JSON(t, &ls)
			for _, x := range ls.Topics {
				if x.Title == title && (x.Lead != "" || x.Status != "open") {
					rec = x
					return true
				}
			}
			return false
		})
		t.Cleanup(func() { op1.Op(t, "topic", "done", rec.ID) })
		if rec.Status != "open" {
			t.Fatalf("new topic %s is %q, want open", rec.ID, rec.Status)
		}
		if rec.Lead == "" {
			t.Fatalf("new topic %s has no lead: %+v", rec.ID, rec)
		}
		// The node records the lead on the topic before it starts the session, so topic show can name a lead that op ps does not list yet.
		fx.Eventually(t, 30e9, func() bool {
			_, ok := op1.Ps(t, rec.Lead)
			return ok
		})
	})
}
