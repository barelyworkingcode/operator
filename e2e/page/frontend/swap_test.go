// feature: C03
// cli: start
// order: last

package frontend

import (
	"os"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// order is the data-sid of the session panes in document order.
func order(t *testing.T, tab *page.Tab) []string {
	t.Helper()
	var ids []string
	tab.Eval(t, `[...document.querySelectorAll('.pane[data-kind="session"][data-sid]')].filter(e => e.dataset.sid !== chiefId()).map(e => e.dataset.sid)`, &ids)
	return ids
}

// TestSwapPanes: dragging a session pane's header onto another swaps the two, Alt+Down on the header swaps back, and a terminal pane
// keeps its size through both.
func TestSwapPanes(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		if !v.IsTablet() { // a drag needs a mouse and the phone shows one pane at a time
			return
		}
		op1 := fx.Load(t).Node(0)
		tool := "swap-term-" + v.Name
		op1.AddTool(t, "local", tool, "--adapter", "terminal", "--path", "/bin/sh", "--arg", "-c", "--arg", "sleep 600")
		term := fx.Name(t, "sw")
		t.Cleanup(func() { op1.Op(t, "kill", term) })
		op1.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", term)
		chat := op1.Session(t)
		op1.WaitState(t, term, "running")
		op1.WaitState(t, chat, "idle")
		host := page.LocalHost(t, op1)
		a, b := host+"/"+term, host+"/"+chat

		tab := v.Open(t)
		tab.OpenPanes(t, a, b)
		head := func(id string) string { return `.pane[data-sid="` + id + `"] .phead` }
		tab.WaitSel(t, head(a))
		want := func(first, second string) {
			t.Helper()
			tab.Wait(t, `(w) => { const o = [...document.querySelectorAll('.pane[data-kind="session"][data-sid]')].filter(e => e.dataset.sid !== chiefId()).map(e => e.dataset.sid); return o[0] === w[0] && o[1] === w[1]; }`, []string{first, second})
		}
		want(a, b)
		box := func(id string) [2]float64 {
			t.Helper()
			tab.Settled(t)
			var r [2]float64
			tab.Eval(t, `(() => { const r = document.querySelector('.pane[data-sid="`+id+`"]').getBoundingClientRect(); return [r.width, r.height]; })()`, &r)
			return r
		}
		before := box(a)

		drag := func(from, to string) {
			t.Helper()
			var c struct{ DX, DY float64 }
			tab.Eval(t, `(() => { const r = (s) => { const b = document.querySelector(s).getBoundingClientRect(); return [b.left + b.width / 2, b.top + b.height / 2]; };
			  const x = r(`+page.JS(from)+`), y = r(`+page.JS(to)+`); return {DX: y[0] - x[0], DY: y[1] - x[1]}; })()`, &c)
			tab.DragStart(t, from)
			tab.DragMove(t, int(c.DX), int(c.DY))
			tab.DragEnd(t)
		}
		drag(head(a), head(b))
		want(b, a)
		if got := box(a); !near(got[0], before[0]) || !near(got[1], before[1]) {
			t.Fatalf("terminal pane was %.1fx%.1f before the swap, %.1fx%.1f after", before[0], before[1], got[0], got[1])
		}

		tab.Press(t, head(b), "Alt+ArrowDown")
		want(a, b)
		if got := box(a); !near(got[0], before[0]) || !near(got[1], before[1]) {
			t.Fatalf("terminal pane was %.1fx%.1f before, %.1fx%.1f after swapping back", before[0], before[1], got[0], got[1])
		}
		// evidence: file and mockup panes had no grip and could not be moved; the owner found them hard to tear out of place.
		doc := filepath.Join(t.TempDir(), "notes.md")
		if err := os.WriteFile(doc, []byte("# notes\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var res struct{ Pane string }
		op1.MustOpJSON(t, &res, "page", "open", doc, "--json")
		fp := `.pane[data-id="p:file:` + res.Pane + `"]`
		tab.WaitSel(t, fp+" > .phead > .grip")
		drag(fp+" > .phead > .grip", head(a))
		tab.Wait(t, `w => { const o = [...document.querySelectorAll(".pane[data-id]")].map(e => e.dataset.id); return o.indexOf(w[0]) >= 0 && o.indexOf(w[0]) < o.indexOf(w[1]); }`, []string{"p:file:" + res.Pane, "p:" + a})
		tab.Click(t, fp+` [data-act="file-close"]`)
		tab.WaitGone(t, fp)
		// the CLI side: both sessions are untouched by the page's swap
		for _, n := range []string{term, chat} {
			if _, ok := op1.Ps(t, n); !ok {
				t.Fatalf("%s is no longer listed after the swaps", n)
			}
		}
	})
}
