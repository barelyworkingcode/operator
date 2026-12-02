// feature: C03
// cli: start
// order: last

package frontend

import (
	"encoding/json"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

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
		if r := op1.Op(t, "tool", "add", "local", tool, "--adapter", "terminal", "--path", "/bin/sh", "--arg", "-c", "--arg", "sleep 600"); r.Exit != 0 {
			t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		term := fx.Name(t, "sw")
		t.Cleanup(func() { op1.Op(t, "kill", term) })
		if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", term); r.Exit != 0 {
			t.Fatalf("start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		chat := op1.Session(t)
		op1.WaitState(t, term, "running")
		op1.WaitState(t, chat, "idle")
		host := localHost(t, op1)
		a, b := host+"/"+term, host+"/"+chat

		tab := v.Open(t)
		openPanes(t, tab, a, b)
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

		var c struct{ DX, DY float64 }
		tab.Eval(t, `(() => { const r = (s) => { const b = document.querySelector(s).getBoundingClientRect(); return [b.left + b.width / 2, b.top + b.height / 2]; };
		  const x = r(`+js(head(a))+`), y = r(`+js(head(b))+`); return {DX: y[0] - x[0], DY: y[1] - x[1]}; })()`, &c)
		tab.DragStart(t, head(a))
		tab.DragMove(t, int(c.DX), int(c.DY))
		tab.DragEnd(t)
		want(b, a)
		if got := box(a); !near(got[0], before[0]) || !near(got[1], before[1]) {
			t.Fatalf("terminal pane was %.1fx%.1f before the swap, %.1fx%.1f after", before[0], before[1], got[0], got[1])
		}

		tab.Press(t, head(b), "Alt+ArrowDown")
		want(a, b)
		if got := box(a); !near(got[0], before[0]) || !near(got[1], before[1]) {
			t.Fatalf("terminal pane was %.1fx%.1f before, %.1fx%.1f after swapping back", before[0], before[1], got[0], got[1])
		}
		// the CLI side: both sessions are untouched by the page's swap
		for _, n := range []string{term, chat} {
			if _, ok := op1.Ps(t, n); !ok {
				t.Fatalf("%s is no longer listed after the swaps", n)
			}
		}
	})
}
