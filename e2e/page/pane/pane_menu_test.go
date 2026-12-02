// feature: B17
// cli: start, stop, kill, rename, ps

package pane

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// menuRow opens the pane's ⋯ menu and returns the selector of one of its rows. The menu is a child of the body, not of the pane.
func menuRow(t *testing.T, tab *page.Tab, pane, act string) string {
	t.Helper()
	tab.Tap(t, pane+` [data-act="pane-menu"]`)
	row := `#hmenu [data-act="` + act + `"]`
	tab.WaitSel(t, row)
	return row
}

// TestPaneEndAndDelete: End session stops the session (ps says exited, the pane shows exited) and keeps it listed; Delete takes two taps, the
// first arms the row (data-armed, "Delete session?") and leaves the session in ps, the second removes it.
func TestPaneEndAndDelete(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		tab, pane := openPane(t, v, op1, name)
		tab.WaitSel(t, pane+` .mark[data-state="idle"]`)

		tab.Tap(t, menuRow(t, tab, pane, "end"))
		row := op1.WaitState(t, name, "exited")
		if row.Reason != "stopped" {
			t.Fatalf("ps: reason %q, want stopped", row.Reason)
		}
		tab.WaitSel(t, pane+` .mark[data-state="exited"]`)
		if _, ok := op1.Ps(t, name); !ok {
			t.Fatalf("op ps no longer lists %s after End session", name)
		}

		del := menuRow(t, tab, pane, "delete")
		tab.Tap(t, del)
		tab.WaitSel(t, del+`[data-armed="1"]`)
		if got := tab.Text(t, del); !strings.HasPrefix(got, "Delete session?") {
			t.Fatalf("armed row reads %q, want it to start with \"Delete session?\"", got)
		}
		if _, ok := op1.Ps(t, name); !ok {
			t.Fatalf("op ps lists no %s after one Delete tap", name)
		}
		// the arm lasts until the menu closes, so the second tap lands whenever it comes
		tab.Tap(t, del)
		fx.Eventually(t, 30*time.Second, func() bool { _, ok := op1.Ps(t, name); return !ok })
		tab.Wait(t, "(s) => !document.querySelector(s)", `#hmenu`)
	})
}

// TestPaneRename: Rename opens the title box; Enter sends rename, and ps shows the new title and not the old one.
func TestPaneRename(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		old := "Old " + name
		if r := op1.Op(t, "rename", name, old); r.Exit != 0 {
			t.Fatalf("rename: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		tab, pane := openPane(t, v, op1, name)

		tab.Tap(t, menuRow(t, tab, pane, "rename"))
		input := pane + " .renameinput"
		tab.WaitSel(t, input)
		next := "New " + name
		tab.Fill(t, input, next)
		tab.Press(t, input, "Enter")

		fx.Eventually(t, 30*time.Second, func() bool { return psRowOf(t, op1, name).Title == next })
		if got := psRowOf(t, op1, name).Title; got == old {
			t.Fatalf("ps title still %q", old)
		}
		tab.Wait(t, `(s) => { const e = document.querySelector(s); return e && e.firstChild.textContent === `+fmt.Sprintf("%q", next)+`; }`, pane+" .ptitle")
	})
}

// TestPaneClose: the ✕ hides the pane and leaves the session as it was.
func TestPaneClose(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		tab, pane := openPane(t, v, op1, name)

		tab.Tap(t, pane+` [data-act="pane-close"]`)
		tab.Wait(t, "(s) => !document.querySelector(s)", pane+` [data-act="pane-close"]`)
		if v.IsTablet() {
			tab.Wait(t, "(s) => !document.querySelector(s)", pane)
		}
		if row, ok := op1.Ps(t, name); !ok || row.State != "idle" {
			t.Fatalf("after the ✕ ps shows %+v (listed %v), want idle", row, ok)
		}
	})
}
