// feature: C02
// cli: start, send

package frontend

import (
	"encoding/json"
	"math"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

type widths struct{ Left, Right, Min float64 }

// paneWidths reads the two panes' sizes along the drag axis (width when side by side, height when stacked), first one first, and the page's
// own minimum along that axis. The page tiles two panes stacked or side by side by the window's shape, so the axis is read, not assumed.
func paneWidths(t *testing.T, tab *page.Tab, a, b string) widths {
	t.Helper()
	tab.Settled(t)
	var w []float64
	tab.Eval(t, `(() => {
	  const r = (s) => document.querySelector('.pane[data-sid="' + s + '"]').getBoundingClientRect();
	  const x = r(`+js(a)+`), y = r(`+js(b)+`), ax = x.left === y.left ? 1 : 0;
	  const k = ax ? "height" : "width", o = ax ? "top" : "left";
	  return x[o] < y[o] ? [x[k], y[k], MIN.pane[ax]] : [y[k], x[k], MIN.pane[ax]];
	})()`, &w)
	return widths{w[0], w[1], w[2]}
}

// gutterBetween is a selector for the gutter right after whichever of the two panes is on the left; the page has others (status, chief).
func gutterBetween(t *testing.T, tab *page.Tab, a, b string) string {
	t.Helper()
	var sel string
	tab.Eval(t, `(() => {
	  const p = (s) => document.querySelector('.pane[data-sid="' + s + '"]');
	  let x = p(`+js(a)+`), y = p(`+js(b)+`);
	  if (x.getBoundingClientRect().left > y.getBoundingClientRect().left) [x, y] = [y, x];
	  const g = x.nextElementSibling;
	  if (!g || !g.classList.contains("gutter") || g.nextElementSibling !== y) return "";
	  return '.gutter[data-split="' + g.dataset.split + '"][data-index="' + g.dataset.index + '"]';
	})()`, &sel)
	if sel == "" {
		t.Fatal("the two panes are not neighbours with a gutter between them")
	}
	return sel
}

// axisOf is 0 when the two panes sit side by side and 1 when they are stacked.
func axisOf(t *testing.T, tab *page.Tab, a, b string) int {
	t.Helper()
	tab.Settled(t)
	var ax int
	tab.Eval(t, `(() => {
	  const r = (s) => document.querySelector('.pane[data-sid="' + s + '"]').getBoundingClientRect();
	  return r(`+js(a)+`).left === r(`+js(b)+`).left ? 1 : 0;
	})()`, &ax)
	return ax
}

// drag moves the mouse d pixels along the axis from the press point.
func drag(tab *page.Tab, t *testing.T, ax, d int) {
	t.Helper()
	if ax == 0 {
		tab.DragMove(t, d, 0)
	} else {
		tab.DragMove(t, 0, d)
	}
}

func js(s string) string { b, _ := json.Marshal(s); return string(b) }

func near(a, b float64) bool { return math.Abs(a-b) <= 1.5 }

func TestGutterDrag(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		if !v.IsTablet() { // the phone shows one pane at a time and has no gutter
			return
		}
		op1 := fx.Load(t).Node(0)
		s1, s2 := op1.Session(t), op1.Session(t)

		var d struct {
			Hosts []struct{ Name, Kind string }
		}
		op1.Op(t, "node", "ls", "--json").JSON(t, &d)
		local := ""
		for _, h := range d.Hosts {
			if h.Kind == "local" {
				local = h.Name
			}
		}
		if local == "" {
			t.Fatalf("op node ls lists no local host: %+v", d.Hosts)
		}
		a, b := local+"/"+s1, local+"/"+s2

		tab := v.Open(t)
		open, _ := json.Marshal([]string{a, b})
		key, _ := json.Marshal(string(open))
		tab.Eval(t, "(localStorage.setItem('op-page-open', "+string(key)+"), true)", new(bool))
		tab.Reload(t)
		tab.WaitSel(t, `.pane[data-sid="`+a+`"]`)
		tab.WaitSel(t, `.pane[data-sid="`+b+`"]`)
		g := gutterBetween(t, tab, a, b)
		ax := axisOf(t, tab, a, b)

		w0 := paneWidths(t, tab, a, b)
		const dx = 120
		tab.DragStart(t, g)
		drag(tab, t, ax, dx)
		tab.DragEnd(t)
		w1 := paneWidths(t, tab, a, b)
		if !near(w1.Left, w0.Left+dx) || !near(w1.Right, w0.Right-dx) {
			t.Fatalf("after a drag of %d: widths %.1f/%.1f, want %.1f/%.1f", dx, w1.Left, w1.Right, w0.Left+dx, w0.Right-dx)
		}
		if w1.Left < w1.Min || w1.Right < w1.Min {
			t.Fatalf("widths %.1f/%.1f are under the page's minimum %.1f", w1.Left, w1.Right, w1.Min)
		}

		var stored string
		tab.Eval(t, "localStorage.getItem('op-page-sizes') || ''", &stored)
		if stored == "" {
			t.Fatal("op-page-sizes is empty after a drag")
		}
		tab.Reload(t)
		g = gutterBetween(t, tab, a, b)
		w2 := paneWidths(t, tab, a, b)
		if !near(w2.Left, w1.Left) || !near(w2.Right, w1.Right) {
			t.Fatalf("after reload widths %.1f/%.1f, want %.1f/%.1f", w2.Left, w2.Right, w1.Left, w1.Right)
		}

		tab.DragStart(t, g)
		drag(tab, t, ax, -60)
		if r := op1.Op(t, "send", s1, "hello"); r.Exit != 0 {
			t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		if r := op1.Op(t, "wait", s1, "--timeout", "20s"); r.Exit != 0 {
			t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		drag(tab, t, ax, -120)
		tab.DragEnd(t)
		w3 := paneWidths(t, tab, a, b)
		if !near(w3.Left, w2.Left-120) || !near(w3.Right, w2.Right+120) {
			t.Fatalf("after a drag of -120 with an update in it: widths %.1f/%.1f, want %.1f/%.1f", w3.Left, w3.Right, w2.Left-120, w2.Right+120)
		}
	})
}
