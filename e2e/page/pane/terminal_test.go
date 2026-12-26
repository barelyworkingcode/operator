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
	return node.MustOp(t, "peek", name, "-n", "200").Stdout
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
		op1.AddTool(t, "local", tool, "--adapter", "terminal", "--path", fx.Load(t).Standin, "--arg", "term")
		termToolMu.Unlock()
		name := fx.Name(t, "tc")
		t.Cleanup(func() { op1.Op(t, "kill", name) })
		op1.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name)
		fx.Eventually(t, 30*time.Second, func() bool { return strings.Contains(screenOf(t, op1, name), "standin-term ready") })

		tab, pane := v.OpenPaneWith(t, op1, name, func(tt *testing.T) *page.Tab {
			tab := v.Open(tt)
			// No animation frames, as in a headless page under load: the layout must settle on the timer fallback.
			tab.InitScript(tt, `window.__raf = window.requestAnimationFrame; window.requestAnimationFrame = () => 0;`)
			return tab
		})
		screen := pane + ` .term`
		tab.WaitSel(t, screen+`[data-term="live"]`)

		var st struct {
			Controls  int
			BarHidden bool
			AutoFocus bool
		}
		tab.Eval(t, `(() => { const p = document.querySelector(`+page.JS(pane)+`), bar = p.querySelector('.tbar'), ta = p.querySelector('.xterm-helper-textarea');
			return {Controls: p.querySelectorAll('.take, .release').length, BarHidden: !!(bar && bar.hidden), AutoFocus: !!ta && document.activeElement === ta}; })()`, &st)
		if st.Controls != 0 || !st.BarHidden || st.AutoFocus {
			t.Fatalf("live terminal pane: controls=%d barHidden=%v autoFocus=%v, want 0, true, false", st.Controls, st.BarHidden, st.AutoFocus)
		}

		typeLine(t, tab, pane, "yes")
		fx.Eventually(t, 30*time.Second, func() bool { return strings.Contains(screenOf(t, op1, name), "standin-term got: yes") })
		// Input is proven with no frames; frames return for xterm's rendering below.
		tab.Eval(t, `(() => { window.requestAnimationFrame = window.__raf; window.__raf = undefined; return 1; })()`, new(int))
		// a plain URL in the output opens in a new tab with noopener when clicked
		const link = "https://example.com/x"
		tab.Eval(t, `(() => { window.__opened = []; window.open = (...a) => { window.__opened.push(a); return null; }; return 1; })()`, new(int))
		typeLine(t, tab, pane, link)
		// Poll on a timer: this wait must not ride on the frame polling the stub replaced.
		tab.WaitTimer(t, `([sel, url]) => [...document.querySelectorAll(sel + ' .xterm-rows > div')].some(r => r.textContent.includes('got: ' + url))`, []string{screen, link})
		// The phone's zoom into the pane starts late without frames and moves the link: let it start, then end, before measuring.
		tab.Settled(t)
		var opened [][]string
		tab.Eval(t, `(async () => {
			await Promise.all(document.getElementById("ws").firstChild.getAnimations().map(a => a.finished));
			const row = [...document.querySelectorAll(`+page.JS(screen+" .xterm-rows > div")+`)].find(r => r.textContent.includes(`+page.JS("got: "+link)+`));
			let at = row.textContent.indexOf("got: ") + 8; const w = document.createTreeWalker(row, NodeFilter.SHOW_TEXT); let n, r = document.createRange();
			while ((n = w.nextNode()) && at >= n.length) at -= n.length;
			r.setStart(n, at); r.setEnd(n, at + 1); const b = r.getBoundingClientRect(), x = b.left + b.width / 2, y = b.top + b.height / 2;
			const fire = (type, el) => (el || document.elementFromPoint(x, y)).dispatchEvent(new MouseEvent(type, {bubbles: true, clientX: x, clientY: y, button: 0}));
			for (let i = 0; i < 50 && !document.querySelector(`+page.JS(screen+" .xterm-cursor-pointer")+`); i++) { fire('mousemove'); await new Promise(r => setTimeout(r, 100)); }
			fire('mousedown'); fire('mouseup'); fire('click');
			return window.__opened;
		})()`, &opened)
		if len(opened) != 1 || len(opened[0]) != 3 || opened[0][0] != link || opened[0][1] != "_blank" || opened[0][2] != "noopener" {
			t.Fatalf("click on %s: window.open calls %v, want [[%s _blank noopener]]", link, opened, link)
		}
	})
}

// TestTerminalToggle: a chat session's Terminal button moves its pane to the live terminal view, attaches the session (op ps counts a viewer,
// op send queues with exit 12), and persists per session across reload; Chat returns to chat view, clears op-page-term, and the viewer leaves.
func TestTerminalToggle(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name, other := op1.Session(t), op1.Session(t)
		op1.WaitState(t, name, "idle")
		op1.WaitState(t, other, "idle")
		host := page.LocalHost(t, op1)
		id, otherID := host+"/"+name, host+"/"+other
		pane, otherPane, card := `.pane[data-sid="`+id+`"]`, `.pane[data-sid="`+otherID+`"]`, `.card[data-sid="`+id+`"] .chead`
		tab := v.Open(t)
		tab.OpenPanes(t, id, otherID)
		if !v.IsTablet() {
			tab.Tap(t, card)
			pane = ".pane"
		}
		tab.WaitSel(t, pane+` .chat:not(.tchat)`)
		reopen := func() {
			t.Helper()
			tab.Reload(t)
			if !v.IsTablet() {
				tab.WaitSel(t, card)
				tab.Settled(t)
				tab.Tap(t, card)
			}
		}

		// a tablet toggles in the bar; a phone has no bar and toggles from the session menu
		toTerm, toChat := `.seg[aria-label="View"] button:nth-child(2)`, `.seg[aria-label="View"] button:nth-child(1)`
		view := func(tb *page.Tab, p, sel string) {
			t.Helper()
			if v.IsTablet() {
				tb.Tap(t, p+` `+sel)
				return
			}
			tb.Tap(t, p+` [data-act="pane-menu"]`)
			tb.Tap(t, `#hmenu [data-act="view"]`)
		}
		// a second window keeps the session in Chat with a draft: its composer follows attach and detach live, never reloaded
		tab2 := v.Open(t)
		tab2.OpenPanes(t, id)
		if !v.IsTablet() {
			tab2.Tap(t, card)
		}
		tab2.WaitSel(t, pane+` .chat:not(.tchat)`)
		tab2.Fill(t, pane+` textarea[name=message]`, "draft")
		composer := func(state string) {
			t.Helper()
			for _, c := range []string{`textarea[name=message]`, `.crow .imgbtn`, `.crow button[type=submit]`} {
				tab2.WaitSel(t, pane+` `+c+state)
			}
		}
		composer(`:not([disabled])`)
		view(tab, pane, toTerm)
		tab.WaitSel(t, pane+` .tchat .term[data-term="live"]`)
		if v.IsTablet() {
			tab.WaitSel(t, pane+` `+toTerm+`[aria-pressed="true"]`)
		}
		fx.Eventually(t, 30*time.Second, func() bool { return psViewers(t, op1, name) > 0 })
		composer(`[disabled]`)
		if r := op1.Op(t, "send", name, "queued"); r.Exit != 12 {
			t.Fatalf("op send %s while in Terminal view: exit %d, want 12: %s%s", name, r.Exit, r.Stdout, r.Stderr)
		}
		reopen()
		tab.WaitSel(t, pane+` .tchat .term[data-term="live"]`)
		if v.IsTablet() {
			tab.WaitSel(t, pane+` `+toTerm+`[aria-pressed="true"]`)
			tab.WaitSel(t, otherPane+` .chat:not(.tchat)`)
		}
		fx.Eventually(t, 30*time.Second, func() bool { return psViewers(t, op1, name) > 0 })

		view(tab, pane, toChat)
		tab.WaitSel(t, pane+` .chat:not(.tchat)`)
		if v.IsTablet() {
			tab.WaitSel(t, pane+` `+toChat+`[aria-pressed="true"]`)
		}
		fx.Eventually(t, 30*time.Second, func() bool { return psViewers(t, op1, name) == 0 })
		composer(`:not([disabled])`) // Send is enabled only with text in the box, so the draft survived
		var stored *string
		if tab.Eval(t, `localStorage.getItem("op-page-term")`, &stored); stored != nil {
			t.Fatalf("op-page-term after Chat: %q, want null", *stored)
		}
		reopen()
		tab.WaitSel(t, pane+` .mark[data-state="idle"]`)
		tab.WaitSel(t, pane+` .chat:not(.tchat)`)

		tname := fx.Name(t, "ts")
		t.Cleanup(func() { op1.Op(t, "kill", tname) })
		op1.MustOp(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", tname, "--terminal")
		ttab, tpane := v.OpenPane(t, op1, tname)
		ttab.WaitSel(t, tpane+` .tchat .term[data-term="live"]`)
		if r := op1.RunPty(t, "attach", tname); r.Exit != 0 {
			t.Fatalf("attach %s: exit %d: %s", tname, r.Exit, r.Stdout)
		}
		fx.Eventually(t, 30*time.Second, func() bool { return psViewers(t, op1, tname) == 1 })
		// an Enter that submits no line, as on the real tool's start dialog
		ttab.Press(t, tpane+xtermKeys, "Enter")
		view(ttab, tpane, toChat)
		ttab.WaitSel(t, tpane+` .chat:not(.tchat)`)
		fx.Eventually(t, 30*time.Second, func() bool { return psViewers(t, op1, tname) == 0 })
		op1.WaitState(t, tname, "idle")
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
	node.MustOpJSON(t, &d, "ps", "local", "--json")
	for _, s := range d.Sessions {
		if s.Name == name {
			return s.Viewers
		}
	}
	t.Fatalf("op ps lists no %s", name)
	return 0
}
