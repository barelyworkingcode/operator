// feature: C12
// cli: start, attach

package pane

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

var sizeLine = regexp.MustCompile(`standin-term (?:ready )?size=(\d+)x(\d+)`)

// sessionSize is the size the stand-in terminal last reported for its own pty: the line it prints at start and after each resize.
func sessionSize(t *testing.T, node *fx.Node, name string) [2]int {
	t.Helper()
	all := sizeLine.FindAllStringSubmatch(screenOf(t, node, name), -1)
	if len(all) == 0 {
		return [2]int{}
	}
	m := all[len(all)-1]
	c, _ := strconv.Atoi(m[1])
	r, _ := strconv.Atoi(m[2])
	return [2]int{c, r}
}

// paneFit is what the page measured for the terminal's slot (the size it sent the node) and the xterm grid's own size, which the node gives back.
type paneFit struct {
	On                string
	FitCols, FitRows  int
	Cols, Rows, Sends int
}

func fitOf(t *testing.T, tab *page.Tab, screen string) paneFit {
	t.Helper()
	var f paneFit
	tab.Eval(t, `(() => { const d = document.querySelector(`+fmt.Sprintf("%q", screen)+`).dataset, n = (k) => parseInt(d[k] || "0", 10);
	  return {On: d.fit || "", FitCols: n("fitCols"), FitRows: n("fitRows"), Cols: n("cols"), Rows: n("rows"), Sends: n("fitSends")}; })()`, &f)
	return f
}

// TestTerminalSize: once the pane is in view the page tells the session its size, so the session's own terminal size equals the xterm grid
// the page draws; on the tablet a gutter drag changes the pane's width and the session follows; when the slot stops counting (the page is
// hidden) the page sends unsize and stops sizing the session, and it sizes it again when it is back.
// Copy and 24-bit colour are not tested: the driver has no clipboard sink and terminal.js has no clipboard addon (story 28 gap).
// The phone's orientation does not change, so only the tablet resizes.
func TestTerminalSize(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		tool := "pts-" + v.Name
		termToolMu.Lock()
		r := op1.Op(t, "tool", "add", "local", tool, "--adapter", "terminal", "--path", fx.Load(t).Standin, "--arg", "term")
		termToolMu.Unlock()
		if r.Exit != 0 {
			t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		name := fx.Name(t, "ts")
		t.Cleanup(func() { op1.Op(t, "kill", name) })
		if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name); r.Exit != 0 {
			t.Fatalf("start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		fx.Eventually(t, 30*time.Second, func() bool { return strings.Contains(screenOf(t, op1, name), "standin-term ready") })

		tab, pane := openPane(t, v, op1, name)
		screen := pane + ` .term`
		tab.WaitSel(t, screen+`[data-term="live"]`)

		// settled: the page counts, and the grid it draws is the size the session reports.
		var f paneFit
		fx.Eventually(t, 30*time.Second, func() bool {
			f = fitOf(t, tab, screen)
			s := sessionSize(t, op1, name)
			return f.On == "on" && f.FitCols > 0 && s == [2]int{f.FitCols, f.FitRows} && f.Cols == f.FitCols && f.Rows == f.FitRows
		})

		if !v.IsTablet() {
			return
		}
		// pane width: drag the gutter beside the pane until the slot's measure changes by a margin.
		var gutter string
		tab.Eval(t, `(() => { const p = document.querySelector(`+fmt.Sprintf("%q", pane)+`);
		  for (const g of [p.previousElementSibling, p.nextElementSibling]) if (g && g.classList.contains("gutter")) return ".gutter[data-split='" + g.dataset.split + "'][data-index='" + g.dataset.index + "']";
		  return ""; })()`, &gutter)
		if gutter == "" {
			t.Fatal("the pane has no gutter beside it")
		}
		for _, dx := range []int{-200, 200} {
			var before paneFit = fitOf(t, tab, screen)
			tab.DragStart(t, gutter)
			tab.DragMove(t, dx, 0)
			tab.DragEnd(t)
			fx.Eventually(t, 30*time.Second, func() bool {
				f = fitOf(t, tab, screen)
				s := sessionSize(t, op1, name)
				return f.FitCols != before.FitCols && s == [2]int{f.FitCols, f.FitRows} && f.Cols == f.FitCols
			})
		}
		// the slot stops counting: unsize, and the session is not sized by a page that is hidden.
		hidden := func(h bool) {
			tab.Eval(t, fmt.Sprintf(`(() => { Object.defineProperty(document, "visibilityState", {configurable: true, get: () => %q}); document.dispatchEvent(new Event("visibilitychange")); return true; })()`,
				map[bool]string{true: "hidden", false: "visible"}[h]), new(bool))
		}
		hidden(true)
		tab.WaitSel(t, screen+`[data-fit="off"]`)
		hidden(false)
		tab.WaitSel(t, screen+`[data-fit="on"]`)
		fx.Eventually(t, 30*time.Second, func() bool {
			f = fitOf(t, tab, screen)
			return sessionSize(t, op1, name) == [2]int{f.FitCols, f.FitRows}
		})
	})
}
