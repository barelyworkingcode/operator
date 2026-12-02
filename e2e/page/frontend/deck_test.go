// feature: C04
// cli: start

package frontend

import (
	"encoding/json"
	"slices"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// shownJS gives the data-id of the one pane on screen ("" when the overview shows).
const shownJS = `(() => { const p = [...document.querySelectorAll('#ws .pane[data-id]')].filter((e) => e.isConnected && e.offsetParent !== null); return p.length === 1 ? p[0].dataset.id : p.length ? "many" : ""; })()`

// openCards sets the saved open panes and reloads; the phone then shows each as a card, and a pane only after a tap.
func openCards(t *testing.T, tab *page.Tab, ids ...string) {
	t.Helper()
	open, _ := json.Marshal(ids)
	key, _ := json.Marshal(string(open))
	tab.Eval(t, "(localStorage.setItem('op-page-open', "+string(key)+"), true)", new(bool))
	tab.Reload(t)
	for _, id := range ids {
		tab.WaitSel(t, `.card[data-sid="`+id+`"]`)
	}
	tab.Settled(t)
}

// TestDeckSwipe: on the phone three open sessions are a deck, one pane on screen at a time. A horizontal swipe steps to the next and a
// swipe back returns; the pager's next and previous buttons do the same.
//
// The swipe is touchstart and touchend dispatched in the page (Playwright has no touch drag), which is what the page's gesture code
// reads. Real finger pan, momentum and the iOS keyboard cannot be emulated in WebKit here (plan risk 6).
func TestDeckSwipe(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		if v.IsTablet() { // the deck is the phone's one-pane view; the tablet tiles
			return
		}
		op1 := fx.Load(t).Node(0)
		s := []string{op1.Session(t), op1.Session(t), op1.Session(t)}
		host := localHost(t, op1)
		for i := range s {
			op1.WaitState(t, s[i], "idle")
			s[i] = host + "/" + s[i]
		}

		tab := v.Open(t)
		openCards(t, tab, s...)
		if n := tab.Count(t, `.card[data-sid]`); n < 3 {
			t.Fatalf("overview shows %d cards, want the 3 open sessions", n)
		}

		// the page's own order of the deck; the first of my sessions that has a successor and a predecessor
		var ord []string
		tab.Eval(t, `phoneOrder()`, &ord)
		idx := func(id string) int {
			for i, o := range ord {
				if o == id {
					return i
				}
			}
			t.Fatalf("%s is not in the deck %v", id, ord)
			return -1
		}
		mid := s[0]
		for _, id := range s {
			if i := idx(id); i > 0 && i < len(ord)-1 {
				mid = id
				break
			}
		}
		i := idx(mid)

		tab.Tap(t, `.card[data-sid="`+mid+`"]`)
		on := func(id string) {
			t.Helper()
			tab.Wait(t, "(w) => "+shownJS+" === w", "p:"+id)
		}
		on(mid)
		head := `#ws .pane[data-id] .phead`
		pg := func(label string) string { return `#crumbs .pager .pg[aria-label="` + label + `"]` }

		tab.Swipe(t, head, -120) // a swipe left is the next session
		on(ord[i+1])
		tab.Swipe(t, head, 120)
		on(mid)

		tab.Tap(t, pg("Next session"))
		on(ord[i+1])
		tab.Tap(t, pg("Previous session"))
		on(mid)

		// a short or mostly vertical swipe is not a step
		tab.Swipe(t, head, -30)
		on(mid)

		// the CLI side: the page's stepping left every session alone
		for _, id := range s {
			name := id[len(host)+1:]
			if _, ok := op1.Ps(t, name); !ok {
				t.Fatalf("%s is no longer listed after stepping", name)
			}
		}
	})
}

// TestDeckClose: on the phone closing a zoomed card moves to the next card, and closing the last moves to the chief.
func TestDeckClose(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		if v.IsTablet() { // the deck is the phone's one-pane view; the tablet tiles
			return
		}
		op1 := fx.Load(t).Node(0)
		s := []string{op1.Session(t), op1.Session(t), op1.Session(t)}
		host := localHost(t, op1)
		for i := range s {
			op1.WaitState(t, s[i], "idle")
			s[i] = host + "/" + s[i]
		}

		tab := v.Open(t)
		openCards(t, tab, s...)
		var ord []string
		tab.Eval(t, `phoneOrder()`, &ord)
		if len(ord) != 4 {
			t.Fatalf("phoneOrder() = %v, want chief plus 3 sessions", ord)
		}
		chief, c1, c2, c3 := ord[0], ord[1], ord[2], ord[3]
		on := func(id string) {
			t.Helper()
			tab.Wait(t, "(w) => "+shownJS+" === w", "p:"+id)
		}

		tab.Tap(t, `.card[data-sid="`+c1+`"]`)
		on(c1)
		tab.Tap(t, `.pane[data-id="p:`+c1+`"] [data-act="pane-close"]`)
		on(c2)
		tab.Tap(t, `#crumbs .pager .pg[aria-label="Next session"]`)
		on(c3)
		tab.Tap(t, `.pane[data-id="p:`+c3+`"] [data-act="pane-close"]`)
		on(chief)

		if got := openSet(t, tab); !slices.Equal(got, []string{c2}) {
			t.Fatalf("op-page-open = %v, want [%s]", got, c2)
		}
	})
}
