// feature: B12
// cli: topic new, topic show, topic done, send

package shell

import (
	"strconv"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestTopicLight: an open topic row shows its whole title, folds its details and Mark done behind the status light, and keeps the light and
// the title as two separate targets. The light is 44px on the phone.
func TestTopicLight(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		title := fx.Name(t, "topic")
		for len(title) < 79 {
			title += " wrapping"
		}
		title = title[:79] + "x"
		id := newTopic(t, op1, title)
		w := op1.Session(t)
		op1.WaitState(t, w, "idle")
		if r := op1.Op(t, "send", w, "--topic", id, "hello"); r.Exit != 0 {
			t.Fatalf("send --topic: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		rec := showTopic(t, op1, id)
		op1.WaitState(t, rec.Lead, "idle")
		op1.WaitState(t, w, "idle")

		tab := v.Open(t)
		tab.Tap(t, `.treesw [data-mode="topic"]`)
		row := `.nodes .trow[data-topic="` + id + `"]`
		light, detail, done := row+` [data-act="tree-toggle"]`, row+" .tdetail", row+` [data-act="tree-done"]`
		tab.WaitSel(t, row)
		tab.Settled(t)

		// the title wraps in full; no light state or chip is lit on a fresh topic
		var tn struct {
			Cut  bool
			Wrap string
		}
		tab.Eval(t, `(() => { const e = document.querySelector('`+row+` .tn'); return {cut: e.scrollWidth > e.clientWidth, wrap: getComputedStyle(e).whiteSpace}; })()`, &tn)
		if tn.Cut || tn.Wrap == "nowrap" {
			t.Fatalf("title is cut: scrollWidth over clientWidth %v, white-space %q", tn.Cut, tn.Wrap)
		}
		if got := tab.Text(t, row+" .tn"); got != title {
			t.Fatalf("title %q, want %q", got, title)
		}
		if n := tab.Count(t, row+" .tasks"); n != 0 {
			t.Fatalf("fresh topic shows %d asks-you chips", n)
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
		if tab.Count(t, done) != 1 || tab.Count(t, row+` .tdetail [data-act="tree-open"]`) != 1 {
			t.Fatal("expanded row lacks Mark done or Open")
		}
		if got := tab.Text(t, detail); !strings.Contains(got, "idle") {
			t.Fatalf("detail %q does not show the idle state", got)
		}
		// Sessions counts the members the topic lists; Waits on names nobody on a fresh topic (it is not the owner).
		var rows map[string]string
		tab.Eval(t, `(() => { const o = {}; document.querySelectorAll('`+detail+` .tdetail-row').forEach(r => { const s = r.querySelectorAll("span"); o[s[0].textContent] = s[1].textContent; }); return o; })()`, &rows)
		if want := strconv.Itoa(len(topicMembers(showTopic(t, op1, id)))); !strings.HasPrefix(rows["Sessions"], want+" ") {
			t.Fatalf("Sessions row %q, topic has %s members", rows["Sessions"], want)
		}
		if w, ok := rows["Waits on"]; !ok || w == "" || w == "you" {
			t.Fatalf("Waits on row %q on a topic nobody waits on", w)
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

		// Mark done is in the expanded row: the first tap arms (a PM runs), the second closes the topic
		tab.Tap(t, done)
		if tab.Count(t, done+"[data-armed]") > 0 {
			tab.Tap(t, done)
		}
		fx.Eventually(t, 30e9, func() bool { return showTopic(t, op1, id).Status == "done" })
	})
}
