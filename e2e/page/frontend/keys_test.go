// feature: C05
// cli: start

package frontend

import (
	"strings"
	"sync"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

var keysToolMu sync.Mutex

// keysDeck opens three sessions as the phone's deck, taps the middle one open and answers the page's order of the deck, the middle
// session's place in it, and a func that waits for the one pane on screen to be id ("" is the overview).
func keysDeck(t *testing.T, v *page.View) (tab *page.Tab, ord []string, mid int, on func(id string)) {
	t.Helper()
	op1 := fx.Load(t).Node(0)
	host := localHost(t, op1)
	var s []string
	for i := 0; i < 3; i++ {
		n := op1.Session(t)
		op1.WaitState(t, n, "idle")
		s = append(s, host+"/"+n)
	}
	tab = v.Open(t)
	openCards(t, tab, s...)
	tab.Eval(t, `phoneOrder()`, &ord)
	pos := func(id string) int {
		for i, o := range ord {
			if o == id {
				return i
			}
		}
		t.Fatalf("%s is not in the deck %v", id, ord)
		return -1
	}
	// the first of my sessions with a predecessor and a successor
	for _, id := range s {
		if i := pos(id); i > 0 && i < len(ord)-1 {
			mid = i
			break
		}
	}
	if mid == 0 {
		t.Fatalf("no session of %v has both neighbours in the deck %v", s, ord)
	}
	on = func(id string) {
		t.Helper()
		want := "p:" + id
		if id == "" {
			want = ""
		}
		tab.Wait(t, "(w) => "+shownJS+" === w", want)
	}
	tab.Tap(t, `.card[data-sid="`+ord[mid]+`"]`)
	on(ord[mid])
	return
}

// TestKeysStepZoomClose: on the phone's one-pane view Ctrl+. steps to the next session, Ctrl+, to the previous, and Ctrl+/ goes up to the
// list of cards (the page's "zoom out"); a card opens a pane again.
// The story names step, zoom and close keys on a tablet with three panes: the page has step previous, step next and up, only on a
// narrow window, and no close key. This tests those.
func TestKeysStepZoomClose(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		if v.IsTablet() { // the keys work in the single-pane view only (stepKeyHandler in page.js)
			return
		}
		tab, ord, mid, on := keysDeck(t, v)
		tab.Press(t, "", "Control+.")
		on(ord[mid+1])
		tab.Press(t, "", "Control+,")
		on(ord[mid])
		tab.Press(t, "", "Control+,")
		on(ord[mid-1])
		tab.Press(t, "", "Control+/")
		on("")
		tab.Tap(t, `.card[data-sid="`+ord[mid]+`"]`)
		on(ord[mid])
	})
}

// TestKeysCustomAndIgnored: a binding saved in op-page-keys replaces the default after a reload (the old key then does nothing); a step key
// pressed in the message box steps and returns the focus to the new pane's message box; and in a focused terminal pane Ctrl+A (bound to up)
// reaches the session as 0x01 without leaving the pane, while after blur Ctrl+A returns to the list.
func TestKeysCustomAndIgnored(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		if v.IsTablet() { // the keys work in the single-pane view only (stepKeyHandler in page.js)
			return
		}
		tab, ord, mid, on := keysDeck(t, v)

		tab.Eval(t, `(localStorage.setItem('op-page-keys', JSON.stringify({prev:'[',next:']',up:'\\'})), true)`, new(bool))
		tab.Reload(t)
		tab.Settled(t)
		tab.WaitSel(t, `.card[data-sid="`+ord[mid]+`"]`)
		tab.Tap(t, `.card[data-sid="`+ord[mid]+`"]`)
		on(ord[mid])
		tab.Press(t, "", "Control+.") // the old binding does nothing
		tab.Press(t, "", "Control+]")
		on(ord[mid+1])
		tab.Press(t, "", "Control+[")
		on(ord[mid])

		// from the message box: the step happens and the focus goes to the new pane's box
		tab.Press(t, `.pane form.compose textarea`, "Control+]")
		on(ord[mid+1])
		tab.Wait(t, `() => document.activeElement && document.activeElement.matches('#ws form.compose textarea')`, nil)
		tab.Press(t, "", "Control+\\")
		on("")

		keysTerminal(t, v)
	})
}

// keysTerminal: while the Terminal view has focus, a step key is a key for the session, not for the page.
func keysTerminal(t *testing.T, v *page.View) {
	t.Helper()
	op1 := fx.Load(t).Node(0)
	tool := "keys-" + v.Name
	keysToolMu.Lock()
	r := op1.Op(t, "tool", "add", "local", tool, "--adapter", "terminal", "--path", fx.Load(t).Standin, "--arg", "term")
	keysToolMu.Unlock()
	if r.Exit != 0 {
		t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	name := fx.Name(t, "kt")
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name); r.Exit != 0 {
		t.Fatalf("start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	peek := func() string {
		t.Helper()
		r := op1.Op(t, "peek", name, "-n", "200")
		if r.Exit != 0 {
			t.Fatalf("peek %s: exit %d: %s%s", name, r.Exit, r.Stdout, r.Stderr)
		}
		return r.Stdout
	}
	fx.Eventually(t, 30*time.Second, func() bool { return strings.Contains(peek(), "standin-term ready") })

	id := localHost(t, op1) + "/" + name
	tab := v.Open(t)
	// xterm sends nothing for Ctrl+/; Ctrl+A is a control key it sends (0x01) and the pty does not turn into a signal, so the up key is bound to a
	tab.Eval(t, `(localStorage.setItem('op-page-keys', JSON.stringify({prev:',',next:'.',up:'a'})), true)`, new(bool))
	openCards(t, tab, id)
	tab.Tap(t, `.card[data-sid="`+id+`"] .chead`)
	pane := ".pane"
	tab.WaitSel(t, pane+` .term[data-term="live"]`)

	sink := pane + ` .xterm-helper-textarea`
	for _, c := range "/keys" {
		tab.Press(t, sink, string(c))
	}
	tab.Press(t, sink, "Enter")
	fx.Eventually(t, 30*time.Second, func() bool { return strings.Contains(peek(), "standin-term keys on") })

	tab.Press(t, sink, "Control+a")
	tab.Press(t, sink, "Enter") // the session's tty hands a line over at Enter
	fx.Eventually(t, 30*time.Second, func() bool { return strings.Contains(peek(), "standin-term key 01") })
	tab.Wait(t, "(w) => "+shownJS+" === w", "p:"+id)

	tab.Eval(t, `(document.activeElement && document.activeElement.blur(), true)`, new(bool))
	tab.Wait(t, `!document.activeElement || !document.activeElement.closest('.term')`, nil)
	tab.Press(t, "", "Control+a") // focus left the terminal: the key is the page's again
	tab.Wait(t, "(w) => "+shownJS+" === w", "")
}
