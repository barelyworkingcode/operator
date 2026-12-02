// feature: C02
// cli: start, send
// order: last

package frontend

import (
	"encoding/json"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// localHost is the node's own host name, the prefix of every session id the page shows.
func localHost(t *testing.T, op1 *fx.Node) string {
	t.Helper()
	var d struct{ Hosts []struct{ Name, Kind string } }
	op1.Op(t, "node", "ls", "--json").JSON(t, &d)
	for _, h := range d.Hosts {
		if h.Kind == "local" {
			return h.Name
		}
	}
	t.Fatalf("op node ls lists no local host: %+v", d.Hosts)
	return ""
}

// openPanes saves ids as the open set and reloads, so the tablet shows exactly those panes beside the chief, in that order.
func openPanes(t *testing.T, tab *page.Tab, ids ...string) {
	t.Helper()
	open, _ := json.Marshal(ids)
	key, _ := json.Marshal(string(open))
	tab.Eval(t, "(localStorage.setItem('op-page-open', "+string(key)+"), true)", new(bool))
	tab.Reload(t)
	for _, id := range ids {
		tab.WaitSel(t, `.pane[data-sid="`+id+`"]`)
	}
	tab.Settled(t)
}

// keysFor are the arrow keys that grow and shrink the first pane along the axis (0 side by side, 1 stacked).
func keysFor(ax int) (grow, shrink string) {
	if ax == 0 {
		return "ArrowRight", "ArrowLeft"
	}
	return "ArrowDown", "ArrowUp"
}

// TestGutterKeysAndReset: a focused gutter moves by 16 px an arrow key and 64 px with Shift (gutterKey in page-panes.js), stops at the
// page's minimum pane size on both sides, and a double click puts the split back to its default.
func TestGutterKeysAndReset(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		if !v.IsTablet() { // the phone shows one pane at a time and has no gutter
			return
		}
		op1 := fx.Load(t).Node(0)
		s1, s2 := op1.Session(t), op1.Session(t)
		a, b := localHost(t, op1)+"/"+s1, localHost(t, op1)+"/"+s2
		tab := v.Open(t)
		openPanes(t, tab, a, b)
		g := gutterBetween(t, tab, a, b)
		ax := axisOf(t, tab, a, b)
		grow, shrink := keysFor(ax)
		first := func() widths { // a is first in the open set, so it is the first pane
			t.Helper()
			return paneWidths(t, tab, a, b)
		}

		w0 := first()
		// paneWidths waits for the layout the key caused to settle
		wantWidths := func(what string, left, right float64) {
			t.Helper()
			if w := first(); !near(w.Left, left) || !near(w.Right, right) {
				t.Fatalf("%s: widths %.1f/%.1f, want %.1f/%.1f", what, w.Left, w.Right, left, right)
			}
		}
		tab.Press(t, g, grow)
		wantWidths("one "+grow, w0.Left+16, w0.Right-16)
		tab.Press(t, g, "Shift+"+shrink)
		wantWidths("Shift+"+shrink, w0.Left+16-64, w0.Right-16+64)

		// to each limit: keep pressing until the first pane stops shrinking, then until the second does; both stop at the page's minimum
		limit := func(key string, side func(widths) float64) {
			t.Helper()
			prev := side(first())
			for i := 0; i < 60; i++ {
				tab.Press(t, g, "Shift+"+key)
				cur := side(first())
				if near(cur, prev) {
					break
				}
				prev = cur
			}
			w := first()
			if !near(side(w), w.Min) {
				t.Fatalf("Shift+%s to the end: %.1f, want the page's minimum %.1f", key, side(w), w.Min)
			}
			tab.Press(t, g, key)
			if got := side(first()); !near(got, side(w)) {
				t.Fatalf("%s at the limit moved the pane from %.1f to %.1f", key, side(w), got)
			}
		}
		limit(shrink, func(w widths) float64 { return w.Left })
		limit(grow, func(w widths) float64 { return w.Right })

		tab.DblClick(t, g)
		if w := first(); !near(w.Left, w0.Left) || !near(w.Right, w0.Right) {
			t.Fatalf("after a double click: widths %.1f/%.1f, want %.1f/%.1f", w.Left, w.Right, w0.Left, w0.Right)
		}
		var stored string
		tab.Eval(t, "localStorage.getItem('op-page-sizes') || ''", &stored)
		if stored != "" && stored != "{}" {
			t.Fatalf("op-page-sizes is %q after a reset, want none", stored)
		}
	})
}

func TestResizeKeepsPlace(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		if !v.IsTablet() { // resizing is by the gutter, which the phone does not have
			return
		}
		op1 := fx.Load(t).Node(0)
		s1, s2 := op1.Session(t), op1.Session(t)
		for i := 0; i < 12; i++ {
			if r := op1.Op(t, "send", s1, "turn-"+itoa(i)+"-end"); r.Exit != 0 {
				t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
			if r := op1.Op(t, "wait", s1, "--timeout", "20s"); r.Exit != 0 {
				t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
		}
		a, b := localHost(t, op1)+"/"+s1, localHost(t, op1)+"/"+s2
		tab := v.Open(t)
		openPanes(t, tab, a, b)
		pane := `.pane[data-sid="` + a + `"]`
		tab.Wait(t, `(s) => { const l = document.querySelector(s + " .log"); return l && l.children.length > 12 && l.scrollHeight > l.clientHeight + 200; }`, pane)

		// scroll the log up to its middle and wait for the page to note the first turn in view; that turn is the one to keep in view.
		// The open's layout has settled (openPanes), so the page no longer ignores scrolls as part of a resize.
		tab.Eval(t, `(() => {
		  const l = document.querySelector(`+js(pane)+` + " .log"), k = [...l.children].filter(c => !c.classList.contains("earlier"));
		  l.scrollTop += k[Math.floor(k.length / 2)].getBoundingClientRect().top - l.getBoundingClientRect().top + 1;
		  return true;
		})()`, new(bool))
		tab.Wait(t, `(s) => { const id = document.querySelector(s).dataset.id; return pinned[id] === false && !!anchor[id]; }`, pane)
		var mark string // the turn's own message text, which is unique in the log
		tab.Eval(t, `(() => { const p = document.querySelector(`+js(pane)+`), e = p.querySelector(".log").children[anchor[p.dataset.id].i];
		  return (e.innerText.match(/turn-\d+-end/) || [""])[0]; })()`, &mark)
		if mark == "" {
			t.Fatal("the first turn in view carries no turn-N-end text")
		}

		// shrink the pane under test, then grow it past where it began (not to its minimum: a pane that small turns into a tile)
		g := gutterBetween(t, tab, a, b)
		grow, shrink := keysFor(axisOf(t, tab, a, b))
		inView := func(when string) {
			t.Helper()
			var got struct {
				Found                      bool
				Top, Bottom, LTop, LBottom float64
			}
			tab.Eval(t, `(() => { const l = document.querySelector(`+js(pane)+` + " .log"), lr = l.getBoundingClientRect();
			  const e = [...l.children].find(c => c.innerText.includes(`+js(mark)+`)); if (!e) return {Found: false};
			  const r = e.getBoundingClientRect(); return {Found: true, Top: r.top, Bottom: r.bottom, LTop: lr.top, LBottom: lr.bottom}; })()`, &got)
			if !got.Found || got.Bottom <= got.LTop || got.Top >= got.LBottom {
				t.Fatalf("%s: the turn %q is not in view (found %v, turn at %.0f-%.0f, log %.0f-%.0f)", when, mark, got.Found, got.Top, got.Bottom, got.LTop, got.LBottom)
			}
		}
		for i := 0; i < 2; i++ {
			tab.Press(t, g, "Shift+"+shrink)
		}
		inView("after shrinking the pane")
		for i := 0; i < 3; i++ {
			tab.Press(t, g, "Shift+"+grow)
		}
		inView("after growing the pane")
	})
}
