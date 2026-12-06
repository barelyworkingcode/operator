// feature: B12
// cli: topic new, topic show, topic done, send

package shell

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestTopicLight: an open topic row shows its title on one line (the full title on hover), its PM and worker summary, folds its details and Mark done behind the status light, and keeps the light and
// the title as two separate targets. The light is 44px on the phone.
func TestTopicLight(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		title := fx.Name(t, "topic")
		for len(title) < 79 {
			title += " wrapping"
		}
		title = title[:79] + "x"
		id := op1.NewTopic(t, title)
		w := op1.Session(t)
		op1.WaitState(t, w, "idle")
		op1.MustOp(t, "send", w, "--topic", id, "hello")
		rec := showTopic(t, op1, id)
		op1.WaitState(t, rec.Lead, "idle")
		op1.WaitState(t, w, "idle")

		tab := v.Open(t)
		tab.Tap(t, `.treesw [data-mode="topic"]`)
		row := `.nodes .trow[data-topic="` + id + `"]`
		light, detail, done := row+` [data-act="tree-toggle"]`, row+" .tdetail", row+` [data-act="tree-done"]`
		tab.WaitSel(t, row)
		tab.Settled(t)

		// one Overview pane holds Status, Nodes and Usage; the title stays on one line with the full text on hover; no chip is lit on a fresh topic
		if tab.Count(t, `.pane[data-kind="status"]`) != 0 || tab.Count(t, `.pane[data-kind="nodes"] [data-part="status"]`) != 1 || tab.Count(t, `.pane[data-kind="nodes"] [data-part="nodes"]`) != 1 {
			t.Fatal("Status and Nodes are not one Overview pane")
		}
		if v.IsTablet() && tab.Count(t, `.pane[data-kind="nodes"] > .phead > [data-act="pane-pin"]`) != 1 {
			t.Fatal("Overview header has no pin button")
		}
		var tn struct {
			Wrap, Title string
		}
		tab.Eval(t, `(() => { const e = document.querySelector('`+row+` .tn'); return {wrap: getComputedStyle(e).whiteSpace, title: e.title}; })()`, &tn)
		if tn.Wrap != "nowrap" || tn.Title != title {
			t.Fatalf("title white-space %q, title attribute %q", tn.Wrap, tn.Title)
		}
		if got := tab.Text(t, row+" .tmeta"); !strings.HasPrefix(got, "PM idle") || !strings.Contains(got, "1 worker") || tab.Count(t, row+" .tlast") != 1 {
			t.Fatalf("row meta %q, want PM idle and 1 worker, and a last line", got)
		}
		if got := tab.Text(t, row+" .tn"); got != title {
			t.Fatalf("title %q, want %q", got, title)
		}
		if n := tab.Count(t, row+` [data-act="tree-answer"]`) + tab.Count(t, row+" .taskrow"); n != 0 {
			t.Fatalf("fresh topic shows %d asks-you elements", n)
		}
		tab.Wait(t, `(sel) => document.querySelector(sel).classList.contains("idle")`, row+" .tlight .light")

		// light size: 44 on the phone, 22 at the sidebar width
		var box struct{ W, H float64 }
		tab.Eval(t, `(() => { const r = document.querySelector('`+light+`').getBoundingClientRect(); return {w: r.width, h: r.height}; })()`, &box)
		min := 22.0
		if v.Touch {
			min = 44
		}
		if box.W < min || box.H < min {
			t.Fatalf("light is %vx%v, want at least %vx%v", box.W, box.H, min, min)
		}

		// folded: no Mark done. The light expands the detail block and a second tap folds it.
		if n := tab.Count(t, done); n != 0 {
			t.Fatalf("folded row has %d Mark done buttons", n)
		}
		tab.Tap(t, light)
		tab.WaitSel(t, detail)
		tab.Wait(t, `(sel) => document.querySelector(sel).getAttribute("aria-expanded") === "true"`, light)
		if tab.Count(t, ".nodes .srow.mem") == 0 {
			t.Fatal("expanded row lists no member sessions")
		}
		if tab.Count(t, done) != 1 || tab.Count(t, row+` .tdetail [data-act="tree-open"]`) != 1 {
			t.Fatal("expanded row lacks Mark done or Open")
		}
		tab.Tap(t, light)
		tab.WaitGone(t, detail)
		tab.Wait(t, `(sel) => document.querySelector(sel).getAttribute("aria-expanded") === "false"`, light)

		// the title opens the lead's window and leaves the light folded
		leadWin := `form.compose[data-sid$="/` + rec.Lead + `"]`
		tab.Tap(t, row+" .ttitle")
		tab.WaitSel(t, leadWin)
		back := func() {
			if v.Touch {
				tab.Tap(t, "button.back")
			}
			tab.WaitSel(t, row)
		}
		back()
		if tab.Count(t, row+` [data-act="tree-toggle"][aria-expanded="true"]`) != 0 {
			t.Fatal("tapping the title expanded the row")
		}

		// Open in the expanded row does the same
		tab.Tap(t, light)
		tab.WaitSel(t, detail)
		tab.Tap(t, row+` .tdetail [data-act="tree-open"]`)
		tab.WaitSel(t, leadWin)
		back()
		tab.WaitSel(t, detail)

		// a worker asking the owner turns the row to Asks you with an Answer button that opens the asking worker
		op1.MustAsWorker(t, w, "ask", "which-road-"+id+"?", "--no-forward")
		tab.WaitSel(t, row+` [data-act="tree-answer"]`)
		tab.Tap(t, row+` [data-act="tree-answer"]`)
		tab.WaitSel(t, `form.compose[data-sid$="/`+w+`"]`)
		back()
		tab.WaitSel(t, detail)

		// no sideways scroll on the phone, with the long title and the asks-you row
		var over bool
		tab.Eval(t, `document.documentElement.scrollWidth > window.innerWidth || (document.querySelector(".phone") !== null && document.querySelector(".phone").scrollWidth > document.querySelector(".phone").clientWidth)`, &over)
		if over && v.Touch {
			t.Fatal("the page scrolls sideways")
		}

		// Mark done is in the expanded row: the first tap arms (a PM runs), the second closes the topic
		tab.Tap(t, done)
		if tab.Count(t, done+"[data-armed]") > 0 {
			tab.Tap(t, done)
		}
		fx.Eventually(t, 30e9, func() bool { return showTopic(t, op1, id).Status == "done" })
	})
}
