// feature: C15
// cli: start

package pane

import (
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

func TestMacHost(t *testing.T) {
	for _, v := range page.AllViews() {
		t.Run(v.Name, func(t *testing.T) {
			if !v.IsTablet() { // The Mac host uses the desktop layout.
				return
			}
			node := fx.Load(t).Node(0)
			name := node.Session(t)
			node.WaitState(t, name, "idle")
			ref := page.LocalHost(t, node) + "/" + name
			tab := v.Open(t)
			tab.MacHost(t)
			tab.Reload(t)
			tab.WaitSel(t, `html[data-host="macos"] header.top`)
			// evidence: the page viewport starts below the Mac title bar, so the top bar needs no gap for the traffic lights.
			tab.Wait(t, `max => parseFloat(getComputedStyle(document.querySelector("header.top")).paddingLeft) < max`, 140)
			tab.Wait(t, `(_) => (window.__hostPosts || []).some(m => m.type === "themeChanged" && /^#[0-9a-f]{6}$/i.test(m.backdrop))`, true)

			tab.Tap(t, `#gearBtn`)
			tab.WaitSel(t, `#settingsPanel`)
			if n := tab.Count(t, `#settingsPanel #hostSettings`); n != 0 {
				t.Fatalf("the Mac host's Settings drawer shows %d iOS App Settings buttons, want none", n)
			}
			var beforeDark int
			tab.Eval(t, `window.__hostPosts.length`, &beforeDark)
			tab.Tap(t, `#settingsPanel [data-pref="theme"] [data-value="dark"]`)
			tab.Wait(t, `start => window.__hostPosts.slice(start).some(m => m.type === "themeChanged" && m.dark === true)`, beforeDark)
			tab.Tap(t, `#gearBtn`)

			tab.Eval(t, `location.hash = "#s=" + encodeURIComponent(`+page.JS(ref)+`)`, new(string))
			pane := `#ws .pane[data-id="p:` + ref + `"]`
			tab.WaitSel(t, pane)
			row := menuRow(t, tab, pane, "host-window")
			tab.Wait(t, `s => document.querySelector(s)?.innerText.split("\n")[0].trim() === "Open in window"`, row)
			tab.Tap(t, row)
			tab.Wait(t, `ref => window.__hostPosts.some(m => m.type === "openWindow" && m.session === ref)`, ref)

			// A live terminal pane inside the host is a native slot (no xterm) and reports its rect and occlusion.
			tool := "mh-" + v.Name
			termToolMu.Lock()
			node.AddTool(t, "local", tool, "--adapter", "terminal", "--path", fx.Load(t).Standin, "--arg", "term")
			termToolMu.Unlock()
			term := fx.Name(t, "tc")
			t.Cleanup(func() { node.Op(t, "kill", term) })
			node.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", term)
			fx.Eventually(t, 30*time.Second, func() bool { return strings.Contains(screenOf(t, node, term), "standin-term ready") })
			tref := page.LocalHost(t, node) + "/" + term
			tab.Eval(t, `location.hash = "#s=" + encodeURIComponent(`+page.JS(tref)+`)`, new(string))
			tpane := `#ws .pane[data-id="p:` + tref + `"]`
			tab.WaitSel(t, tpane+` .native-term-slot[data-session="`+tref+`"]`)
			tab.Wait(t, `s => !document.querySelector(s + " .xterm")`, tpane)
			tab.Wait(t, `id => window.__hostPosts.some(m => m.type === "terminalSlots" && m.occluded === false && m.slots.some(s => s.id === id && s.width > 0 && s.height > 0))`, tref)
			var posts int
			tab.Eval(t, `window.__hostPosts.length`, &posts)
			menuRow(t, tab, tpane, "host-window")
			tab.Wait(t, `n => window.__hostPosts.slice(n).some(m => m.type === "terminalSlots" && m.occluded === true)`, posts)
			tab.Eval(t, `window.__hostPosts.length`, &posts)
			tab.Press(t, "", "Escape")
			tab.Wait(t, `n => window.__hostPosts.slice(n).some(m => m.type === "terminalSlots" && m.occluded === false)`, posts)

			// A pane zoomed away stays listed at 0x0; a wide-window panel without a scrim and the mode view occlude.
			last := `const m = [...window.__hostPosts].reverse().find(m => m.type === "terminalSlots"); `
			tab.Eval(t, `(zoomTo("p:" + `+page.JS(ref)+`), "ok")`, new(string))
			tab.Wait(t, `id => { `+last+`return m.occluded === false && m.slots.some(s => s.id === id && s.width === 0 && s.height === 0); }`, tref)
			tab.Eval(t, `(zoomTo("root"), "ok")`, new(string))
			tab.Wait(t, `id => { `+last+`return m.occluded === false && m.slots.some(s => s.id === id && s.width > 0 && s.height > 0); }`, tref)
			tab.Eval(t, `window.__hostPosts.length`, &posts)
			tab.Tap(t, `#gearBtn`)
			tab.Wait(t, `n => window.__hostPosts.slice(n).some(m => m.type === "terminalSlots" && m.occluded === true)`, posts)
			tab.Eval(t, `window.__hostPosts.length`, &posts)
			tab.Tap(t, `#gearBtn`)
			tab.Wait(t, `n => window.__hostPosts.slice(n).some(m => m.type === "terminalSlots" && m.occluded === false)`, posts)
			tab.Tap(t, `#modes [data-mode="triage"]`)
			tab.Wait(t, `(_) => { `+last+`return m.occluded === true; }`, true)
			tab.Tap(t, `#modes [data-mode="workspace"]`)
			tab.Wait(t, `(_) => { `+last+`return m.occluded === false; }`, true)

			// evidence: one pending ask hid every native terminal. The ask bar now hides only the slots it covers.
			// A card goes in the page's own bar with its 5 s ask poll held; the page's observer posts the slots.
			tab.Eval(t, `(zoomTo("p:" + `+page.JS(tref)+`), "ok")`, new(string))
			ask := func(h, want string) {
				var n int
				tab.Eval(t, `(asksBusy = true, asksBar().replaceChildren(Object.assign(document.createElement("div"), {style: "height:`+h+`"})), window.__hostPosts.length)`, &n)
				tab.Wait(t, `n => window.__hostPosts.slice(n).some(m => m.type === "terminalSlots" && m.occluded === false && m.slots.some(s => s.id === `+page.JS(tref)+` && `+want+`))`, n)
			}
			ask("50vh", "s.width === 0 && s.height === 0") // the bar covers the zoomed pane's slot
			ask("4px", "s.width > 0 && s.height > 0")      // a short bar ends above it
			tab.Eval(t, `(asksBar().replaceChildren(), asksBusy = false, zoomTo("root"), "ok")`, new(string))

			// A solo host window shows only its session: no top bar, the seeded layout untouched.
			solo := v.Open(t)
			solo.MacHost(t, tref)
			solo.SetStorage(t, "op-page-open", page.JS([]string{ref}))
			solo.Reload(t)
			solo.Wait(t, `id => { const e = document.querySelector('.native-term-slot[data-session="' + id + '"]'); return e && e.getBoundingClientRect().width > 0 && document.querySelectorAll(".native-term-slot").length === 1 && getComputedStyle(document.querySelector("header.top")).display === "none"; }`, tref)
			var seeded string
			solo.Eval(t, `localStorage.getItem("op-page-open")`, &seeded)
			if seeded != `[`+page.JS(ref)+`]` {
				t.Fatalf("solo window changed the seeded layout to %s", seeded)
			}

			// Dragging a pane header more than 24 px past the window edge opens it in a window at the release point and closes only that pane.
			var dx float64
			tab.Eval(t, `(() => { const r = document.querySelector(`+page.JS(tpane+" .phead")+`).getBoundingClientRect(); return innerWidth + 32 - (r.left + r.width / 2); })()`, &dx)
			tab.Eval(t, `window.__hostPosts.length`, &posts)
			tab.DragStart(t, tpane+" .phead")
			tab.DragMove(t, int(dx), 0)
			tab.DragEnd(t)
			tab.Wait(t, `a => window.__hostPosts.slice(a[0]).some(m => m.type === "openWindow" && m.session === a[1] && m.x > innerWidth + 24 && Number.isFinite(m.y))`, []any{posts, tref})
			tab.WaitGone(t, tpane)
			tab.WaitSel(t, pane)

			// A mockup pane dragged out goes to the host as a preview window and leaves only this workspace; #p= brings it back.
			slug := fx.Name(t, "mh")
			makeMockup(t, node, slug, "Heading "+slug)
			mid := openMockup(t, &v, tab, node, slug)
			mpane := `#ws .pane[data-id="p:mockup:` + mid + `"]`
			tab.Eval(t, `(() => { const r = document.querySelector(`+page.JS(mpane+" .phead")+`).getBoundingClientRect(); return innerWidth + 32 - (r.left + r.width / 2); })()`, &dx)
			tab.Eval(t, `window.__hostPosts.length`, &posts)
			tab.DragStart(t, mpane+" .phead")
			tab.DragMove(t, int(dx), 0)
			tab.DragEnd(t)
			tab.Wait(t, `a => window.__hostPosts.slice(a[0]).some(m => m.type === "openWindow" && m.preview === "mockup:" + a[1] && !("session" in m) && m.x > innerWidth + 24 && Number.isFinite(m.y))`, []any{posts, mid})
			tab.WaitGone(t, mpane)
			tab.Wait(t, `id => MOCKUPS.some(m => m.id === id)`, mid)

			// A preview solo window shows that mockup alone, loaded, without the top bar.
			psolo := v.Open(t)
			psolo.MacHost(t, "mockup:"+mid)
			psolo.Reload(t)
			psolo.Wait(t, `id => { const ps = document.querySelectorAll("#ws .pane[data-id]"); return ps.length === 1 && ps[0].dataset.id === "p:mockup:" + id && ps[0].dataset.state === "loaded" && getComputedStyle(document.querySelector("header.top")).display === "none"; }`, mid)

			tab.Eval(t, `location.hash = "#p=" + encodeURIComponent("mockup:" + `+page.JS(mid)+`)`, new(string))
			tab.WaitSel(t, mpane)
		})
	}
}
