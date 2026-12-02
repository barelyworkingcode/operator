// feature: C09
// cli: start

package frontend

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// composePane starts a session, opens its pane and answers the tab and the pane's selector.
func composePane(t *testing.T, v *page.View, say []string) (*page.Tab, string, string) {
	t.Helper()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	op1.WaitState(t, name, "idle")
	if len(say) > 0 {
		journalSay(t, op1, name, say)
	}
	id := localHost(t, op1) + "/" + name
	tab := v.Open(t)
	openSessions(t, v, tab, id)
	pane := `.pane[data-sid="` + id + `"]`
	if v.Touch {
		tab.Tap(t, `.card[data-sid="`+id+`"] .chead`)
		pane = ".pane"
	}
	tab.WaitSel(t, pane+" .compose textarea")
	tab.Settled(t)
	return tab, pane, id
}

// TestComposeSize: on the tablet the handle drags the message box taller and the box keeps that height, clamped to 60% of the pane; on
// the phone there is no handle and the box sizes by its content. At both widths the box's buttons fit inside it.
func TestComposeSize(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		tab, pane, _ := composePane(t, v, nil)
		ta, grip := pane+" .compose textarea", pane+" .boxgrip"
		height := func(sel string) int {
			var h int
			tab.Eval(t, `Math.round(document.querySelector(`+"`"+sel+"`"+`).getBoundingClientRect().height)`, &h)
			return h
		}
		fits := func() {
			t.Helper()
			var bad []string
			tab.Eval(t, `(() => { const c = document.querySelector(`+"`"+pane+" .compose`"+`), bad = []; for (const e of [c, c.querySelector(".crow")]) if (e.scrollWidth > e.clientWidth) bad.push(e.className + " " + e.scrollWidth + ">" + e.clientWidth); const r = c.getBoundingClientRect(); for (const b of c.querySelectorAll("button")) { const x = b.getBoundingClientRect(); if (x.width && (x.left < r.left - 1 || x.right > r.right + 1)) bad.push("button " + b.title + " outside the box"); } return bad; })()`, &bad)
			if len(bad) > 0 {
				t.Errorf("compose buttons overflow the box: %v", bad)
			}
		}
		fits()
		if !v.IsTablet() {
			// under 640 px the page sizes the box by its content and shows no handle (page-images.js, "no handle")
			var shown string
			tab.Eval(t, `getComputedStyle(document.querySelector(`+"`"+grip+"`"+`)).display`, &shown)
			if shown != "none" {
				t.Errorf("the phone shows the resize handle (display %q)", shown)
			}
			var bad []string
			tab.Eval(t, `(() => { const q = s => document.querySelector(`+"`"+pane+" `+s"+`), r = e => e.getBoundingClientRect(), t = q("textarea"), c = q(".crow"), bs = [...c.querySelectorAll("button")].map(r).filter(x => x.width), bad = []; t.focus(); const o = getComputedStyle(t); if (bs.some((x, i) => x.left != bs[0].left || (i && x.top < bs[i - 1].bottom))) bad.push("buttons not stacked in one column"); if (Math.abs(r(t).top - r(c).top) > 1 || Math.abs(r(t).bottom - r(c).bottom) > 1) bad.push("box and stack differ in height"); if (parseFloat(o.outlineOffset) + parseFloat(o.outlineWidth) > 0) bad.push("focus ring outside the box"); return bad; })()`, &bad)
			if len(bad) > 0 {
				t.Errorf("phone compose row: %v", bad)
			}
			return
		}
		h0 := height(ta)
		tab.DragStart(t, grip)
		tab.DragMove(t, 0, -120)
		tab.DragEnd(t)
		tab.Wait(t, `(a) => document.querySelector(a[0]).getBoundingClientRect().height >= a[1] + 100`, []any{ta, h0})
		h1 := height(ta)
		if h1 < h0+100 {
			t.Fatalf("height %d after a 120 px drag up from %d", h1, h0)
		}
		tab.Settled(t)
		fits()

		// a drag far past the cap stops at 60% of the pane
		tab.DragStart(t, grip)
		tab.DragMove(t, 0, -2000)
		tab.DragEnd(t)
		var cap int
		tab.Eval(t, `Math.floor(document.querySelector(`+"`"+pane+"`"+`).clientHeight * 0.6)`, &cap)
		tab.Wait(t, `(a) => Math.round(document.querySelector(a[0]).getBoundingClientRect().height) >= a[1] - 1`, []any{ta, cap})
		if h := height(ta); h > cap+1 {
			t.Errorf("height %d past the cap %d", h, cap)
		}
		fits()

		// the size is kept: a reload brings the box back at it
		tab.Reload(t)
		tab.WaitSel(t, pane+" .compose textarea")
		tab.Settled(t)
		tab.Wait(t, `(a) => Math.round(document.querySelector(a[0]).getBoundingClientRect().height) >= a[1] - 1`, []any{ta, cap})
	})
}

// clipSink records what the page copies: the clipboard of headless WebKit cannot be read, so the driver wraps the two ways the page writes.
const clipSink = `window.__clip = [];
(() => {
  if (navigator.clipboard) navigator.clipboard.writeText = (t) => { window.__clip.push(String(t)); return Promise.resolve(); };
  const ex = document.execCommand.bind(document);
  document.execCommand = (c, ...r) => { if (c === "copy") { const s = document.querySelector("textarea.copyshim"); window.__clip.push(s ? s.value : ""); return true; } return ex(c, ...r); };
})();`

// TestComposeIcons: the copy icon is on the latest reply only, and tapping it copies that reply's text.
func TestComposeIcons(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		tag := fx.Name(t, "copy")
		journalSay(t, op1, name, []string{tag + " first reply", tag + " last reply"})
		id := localHost(t, op1) + "/" + name

		tab := v.Open(t)
		tab.InitScript(t, clipSink)
		openSessions(t, v, tab, id)
		pane := `.pane[data-sid="` + id + `"]`
		if v.Touch {
			tab.Tap(t, `.card[data-sid="`+id+`"] .chead`)
			pane = ".pane"
		}
		tab.WaitText(t, pane+" .log", "echo: standin journal")
		tab.Settled(t)
		btn := pane + " .log .replycopy"
		tab.WaitSel(t, btn)
		if n := tab.Count(t, btn); n != 1 {
			t.Fatalf("%d copy icons on replies, want 1 (the latest)", n)
		}
		// the stand-in echoes the send as the latest reply; the journal's lines are the replies before it
		var owner string
		tab.Eval(t, `document.querySelector(`+"`"+btn+"`"+`).closest(".agent").innerText`, &owner)
		if !strings.Contains(owner, "echo: standin journal") || strings.Contains(owner, tag) {
			t.Errorf("the copy icon is on %q, not the latest reply", owner)
		}
		tab.Tap(t, btn)
		tab.Wait(t, `() => window.__clip.length > 0`, nil)
		var got []string
		tab.Eval(t, `window.__clip`, &got)
		if len(got) != 1 || !strings.HasPrefix(got[0], "echo: standin journal ") || !strings.Contains(owner, got[0]) {
			t.Fatalf("copied %q, want the latest reply's text %q", got, owner)
		}
		tab.Wait(t, `(s) => document.querySelector(s).dataset.state === "copied"`, btn)
	})
}
