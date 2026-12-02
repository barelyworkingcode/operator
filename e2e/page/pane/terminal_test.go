// feature: B24
// cli: start, attach, peek, send

package pane

import (
	"strings"
	"sync"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

var termToolMu sync.Mutex

const xtermKeys = ` .xterm-helper-textarea`

// screenOf is the terminal session's screen as op peek prints it.
func screenOf(t *testing.T, node *fx.Node, name string) string {
	t.Helper()
	r := node.Op(t, "peek", name, "-n", "200")
	if r.Exit != 0 {
		t.Fatalf("peek %s: exit %d: %s%s", name, r.Exit, r.Stdout, r.Stderr)
	}
	return r.Stdout
}

// typeLine types text and Enter into the terminal's key sink, as a keyboard does.
func typeLine(t *testing.T, tab *page.Tab, pane, text string) {
	t.Helper()
	sink := pane + xtermKeys
	for _, c := range text {
		tab.Press(t, sink, string(c))
	}
	tab.Press(t, sink, "Enter")
}

// TestTerminalInput: a terminal session's pane opens live with no Take control / Release controls, hides the empty toolbar, does not steal
// focus, and delivers typed keys directly to the session (op peek).
func TestTerminalInput(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		tool := "ptc-" + v.Name
		termToolMu.Lock()
		r := op1.Op(t, "tool", "add", "local", tool, "--adapter", "terminal", "--path", fx.Load(t).Standin, "--arg", "term")
		termToolMu.Unlock()
		if r.Exit != 0 {
			t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		name := fx.Name(t, "tc")
		t.Cleanup(func() { op1.Op(t, "kill", name) })
		if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name); r.Exit != 0 {
			t.Fatalf("start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		fx.Eventually(t, 30*time.Second, func() bool { return strings.Contains(screenOf(t, op1, name), "standin-term ready") })

		tab, pane := openPane(t, v, op1, name)
		screen := pane + ` .term`
		tab.WaitSel(t, screen+`[data-term="live"]`)

		var st struct {
			Controls  int
			BarHidden bool
			AutoFocus bool
		}
		tab.Eval(t, `(() => { const p = document.querySelector(`+jsq(pane)+`), bar = p.querySelector('.tbar'), ta = p.querySelector('.xterm-helper-textarea');
			return {Controls: p.querySelectorAll('.take, .release').length, BarHidden: !!(bar && bar.hidden), AutoFocus: !!ta && document.activeElement === ta}; })()`, &st)
		if st.Controls != 0 || !st.BarHidden || st.AutoFocus {
			t.Fatalf("live terminal pane: controls=%d barHidden=%v autoFocus=%v, want 0, true, false", st.Controls, st.BarHidden, st.AutoFocus)
		}

		typeLine(t, tab, pane, "yes")
		fx.Eventually(t, 30*time.Second, func() bool { return strings.Contains(screenOf(t, op1, name), "standin-term got: yes") })
	})
}

// TestTerminalToggle: a chat session's Terminal button moves its pane to the live terminal view, which attaches the session (op ps counts a
// viewer and op send queues with exit 12); Chat returns the pane to the chat view and the viewer leaves.
func TestTerminalToggle(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		tab, pane := openPane(t, v, op1, name)
		tab.WaitSel(t, pane+` .chat:not(.tchat)`)

		// a tablet toggles in the bar; a phone has no bar and toggles from the session menu
		toTerm, toChat := `.seg[aria-label="View"] button:nth-child(2)`, `.seg[aria-label="View"] button:nth-child(1)`
		if v.IsTablet() {
			toTerm, toChat = pane+` `+toTerm, pane+` `+toChat
		}
		view := func(sel string) {
			t.Helper()
			if v.IsTablet() {
				tab.Tap(t, sel)
				return
			}
			tab.Tap(t, pane+` [data-act="pane-menu"]`)
			tab.Tap(t, `#hmenu [data-act="view"]`)
		}
		view(toTerm)
		tab.WaitSel(t, pane+` .tchat .term[data-term="live"]`)
		if v.IsTablet() {
			tab.WaitSel(t, toTerm+`[aria-pressed="true"]`)
		}
		fx.Eventually(t, 30*time.Second, func() bool { return psViewers(t, op1, name) > 0 })
		if r := op1.Op(t, "send", name, "queued"); r.Exit != 12 {
			t.Fatalf("op send %s while in Terminal view: exit %d, want 12: %s%s", name, r.Exit, r.Stdout, r.Stderr)
		}

		view(toChat)
		tab.WaitSel(t, pane+` .chat:not(.tchat)`)
		if v.IsTablet() {
			tab.WaitSel(t, toChat+`[aria-pressed="true"]`)
		}
		fx.Eventually(t, 30*time.Second, func() bool { return psViewers(t, op1, name) == 0 })
	})
}

func psViewers(t *testing.T, node *fx.Node, name string) int {
	t.Helper()
	var d struct {
		Sessions []struct {
			Name    string `json:"name"`
			Viewers int    `json:"viewers"`
		} `json:"sessions"`
	}
	node.Op(t, "ps", "local", "--json").JSON(t, &d)
	for _, s := range d.Sessions {
		if s.Name == name {
			return s.Viewers
		}
	}
	t.Fatalf("op ps lists no %s", name)
	return 0
}
