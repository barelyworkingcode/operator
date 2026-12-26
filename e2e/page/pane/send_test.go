// feature: B19
// cli: start, send, peek, wait, stop

package pane

import (
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// peekCount is how many of the operator's own lines ("> " in peek) hold text; the stand-in's echo is the model and is not counted.
func peekCount(t *testing.T, node *fx.Node, name, text string) int {
	t.Helper()
	n := 0
	for _, l := range node.PeekLines(t, name, "-n", "200") {
		if strings.HasPrefix(l, "> ") && strings.Contains(l, text) {
			n++
		}
	}
	return n
}

// TestSendFromPage: a line typed and sent shows at once as a pending (italic) bubble, merges into the one transcript bubble when the node
// echoes it, and reaches the session exactly once. The reply is never asserted. A typed draft survives a reload until it is sent; in
// the iOS host a reload keeps the zoomed pane.
func TestSendFromPage(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		tab, pane := v.OpenPane(t, op1, name)

		text := "draft-x-" + strings.ReplaceAll(name, "/", "-")
		box := pane + ` textarea[name="message"]`
		tab.WaitSel(t, box+":not([disabled])")
		// a typed draft survives a reload, and sending clears it
		id := page.LocalHost(t, op1) + "/" + name
		tab.Fill(t, box, text)
		pane = tab.OpenPane(t, id)
		box = pane + ` textarea[name="message"]`
		tab.Wait(t, `(a) => document.querySelector(a.b)?.value === a.t`, map[string]string{"b": box, "t": text})
		tab.Tap(t, pane+` form.compose button[type="submit"]`)

		// pending, then merged: the pending bubble leaves and exactly one transcript bubble holds the text
		tab.Wait(t, `(a) => { const m=[...document.querySelectorAll(a.p+" .msg.op")].filter(x=>x.textContent.includes(a.t));
			return m.length===1 && !m[0].classList.contains("pending") }`, map[string]string{"p": pane, "t": text})
		if n := tab.Count(t, pane+" .msg.op.pending"); n != 0 {
			t.Fatalf("%d pending bubbles remain after the echo", n)
		}
		if got := peekCount(t, op1, name, text); got != 1 {
			t.Fatalf("peek holds the line %d times, want once", got)
		}
		// A spoken send: the model reads the via label and the voice line; peek shows the words alone.
		op1.WaitState(t, name, "idle")
		spoken := "spoken-x-" + strings.ReplaceAll(name, "/", "-")
		var ok bool
		tab.Eval(t, `call("local","send",{name:`+page.JS(name)+`,text:`+page.JS(spoken)+`,voice:true}).then(() => true)`, &ok)
		op1.WaitState(t, name, "idle")
		var raw string
		tab.Eval(t, `call("local","transcript",{name:`+page.JS(name)+`,raw:true}).then(r => r.entries.filter(e => e.text === `+page.JS(spoken)+`).map(e => e.raw).join("\n"))`, &raw)
		if !strings.Contains(raw, `via="voice"`) || !strings.Contains(raw, "via voice dictation") {
			t.Fatalf("the spoken send reached the model as %q", raw)
		}
		if got := peekCount(t, op1, name, spoken); got != 1 {
			t.Fatalf("peek holds the spoken line %d times, want once", got)
		}
		pane = tab.OpenPane(t, id)
		tab.Wait(t, `(b) => document.querySelector(b)?.value === ""`, pane+` textarea[name="message"]`)
		op1.WaitState(t, name, "idle")
		ios := v.Open(t)
		ios.IOSHost(t)
		hpane := ios.OpenPane(t, page.LocalHost(t, op1)+"/"+name)
		ios.WaitSel(t, `html[data-host="ios"]`)
		// The pane menu's Voice chat asks the app for Voice Mode on this session.
		ios.Tap(t, menuRow(t, ios, hpane, "host-voice"))
		ios.Wait(t, `ref => (window.__hostPosts || []).some(m => m.type === "openVoice" && m.session === ref)`, id)
		// ⋯ › Quick capture sends a line to the inbox picked once per chief; the inbox's own draft, the zoom and the mode stay as they were.
		inbox := op1.Session(t)
		op1.WaitState(t, inbox, "idle")
		inboxID := page.LocalHost(t, op1) + "/" + inbox
		keep := "keep-x-" + strings.ReplaceAll(name, "/", "-")
		// the inbox's message box holds a draft, as if typed in its pane earlier
		ios.Eval(t, `(drafts[`+page.JS(inboxID)+`] = `+page.JS(keep)+`, draftSave(`+page.JS(inboxID)+`), true)`, new(bool))
		var before, after string
		ios.Eval(t, `zoom + "|" + MODE`, &before)
		for i, line := range []string{"cap-1-", "cap-2-"} {
			line += strings.ReplaceAll(inbox, "/", "-")
			ios.Tap(t, menuRow(t, ios, hpane, "capture"))
			if i == 0 {
				ios.Tap(t, `#quickCapture[open][data-state="pick"] [data-sid="`+inboxID+`"]`)
			}
			ios.WaitSel(t, `#quickCapture[open][data-state="write"]`)
			ios.WaitText(t, `#quickCapture [data-dest]`, inbox)
			ios.Fill(t, `#quickCapture textarea[name="capture"]`, line)
			ios.Tap(t, `#quickCapture [data-act="capture-send"]`)
			ios.Wait(t, `() => !document.querySelector("#quickCapture[open]")`, true)
			fx.Eventually(t, 30*time.Second, func() bool { return peekCount(t, op1, inbox, line) == 1 })
			if n := peekCount(t, op1, name, line); n != 0 {
				t.Fatalf("the capture reached the pane's own session %d times", n)
			}
		}
		ios.Wait(t, `(a) => drafts[a.id] === a.t && JSON.parse(localStorage.getItem("op-page-drafts") || "{}")[a.id] === a.t`, map[string]string{"id": inboxID, "t": keep})
		// An inbox that has ended brings the picker back without it; Esc closes the sheet and leaves the zoom.
		op1.MustOp(t, "stop", inbox)
		op1.WaitState(t, inbox, "exited")
		ios.Wait(t, `id => !!S[id] && isEnded(S[id])`, inboxID)
		ios.Tap(t, menuRow(t, ios, hpane, "capture"))
		ios.WaitSel(t, `#quickCapture[open][data-state="pick"]`)
		if n := ios.Count(t, `#quickCapture [data-sid="`+inboxID+`"]`); n != 0 {
			t.Fatalf("the ended inbox is offered %d times", n)
		}
		ios.Press(t, "", "Escape")
		ios.Wait(t, `() => !document.querySelector("#quickCapture[open]")`, true)
		ios.Eval(t, `zoom + "|" + MODE`, &after)
		if after != before {
			t.Fatalf("Quick Capture moved the workspace from %q to %q", before, after)
		}
		// The page tells the rail whether a usable message box shows.
		lastComposer := `want => (window.__hostPosts || []).filter(m => m.type === "composer").at(-1)?.visible === want`
		if v.IsTablet() {
			// Quick Jump lists Quick Capture; the phone has no keyboard for Ctrl+K
			ios.Press(t, "body", "Control+K")
			ios.Fill(t, `#quickJump[open] input`, "capture")
			ios.Press(t, `#quickJump input`, "Enter")
			ios.WaitSel(t, `#quickCapture[open]`)
			ios.Press(t, "", "Escape")
			ios.Eval(t, `(document.documentElement.setAttribute("data-rail", ""), true)`, new(bool))
			ios.Wait(t, lastComposer, true)
			ios.Wait(t, `p => getComputedStyle(document.querySelector(p + " form.compose > .crow")).display === "none"`, hpane)
			ios.Wait(t, `() => {
				const gear = document.querySelector("#gearBtn").getBoundingClientRect();
				const out = document.querySelector("#outBtn").getBoundingClientRect();
				return gear.width > 0 && gear.left >= out.right && gear.top < out.bottom && gear.bottom > out.top;
			}`, true)
			ios.Tap(t, "#gearBtn")
			ios.WaitSel(t, "#settingsPanel[data-state=open] #hostSettings")
			ios.Press(t, "", "Escape")
			ios.Tap(t, `#modes [data-mode="triage"]`)
			ios.Wait(t, lastComposer, false)
			ios.Wait(t, `() => !document.querySelector("#gearBtn").getClientRects().length`, true)
			return
		}
		// While a session is zoomed the narrow iOS host keeps one row in its top bar, the back row with the gear, with no band kept free at its right end.
		ios.Wait(t, `(_) => getComputedStyle(document.querySelector("#modes")).display === "none" &&
			document.querySelector("#gearBtn").getClientRects().length === 1 &&
			!!document.querySelector("#crumbs .back")?.getClientRects().length && document.querySelector("#gearBtn").getBoundingClientRect().top < document.querySelector("#crumbs .back").getBoundingClientRect().bottom &&
			parseFloat(getComputedStyle(document.querySelector("header.top")).paddingRight) < 52`, true)
		// With the rail up, the box drops its own buttons; the rail's Send and Attach below still act on it.
		ios.Eval(t, `(document.documentElement.setAttribute("data-rail", ""), true)`, new(bool))
		ios.Wait(t, `p => getComputedStyle(document.querySelector(p + " form.compose > .crow")).display === "none"`, hpane)
		ios.Wait(t, lastComposer, true)
		ios.Wait(t, `(_) => !!document.querySelector("#crumbs .back")?.getClientRects().length`, true)
		hosted := "page-host-send-" + strings.ReplaceAll(name, "/", "-")
		ios.WaitSel(t, hpane+` textarea[name="message"]:not([disabled])`)
		ios.Fill(t, hpane+` textarea[name="message"]`, hosted)
		// another tab on the same session stores a newer draft before this one sends; the send leaves it
		other := "draft-y-" + strings.ReplaceAll(name, "/", "-")
		ios.SetStorage(t, "op-page-drafts", page.JS(map[string]string{id: other}))
		ios.Eval(t, `(document.dispatchEvent(new CustomEvent("op-host-compose", {detail: "send"})), true)`, new(bool))
		ios.Wait(t, `(a) => [...document.querySelectorAll(a.p+" .msg.op")].some(x=>x.textContent.includes(a.t) && !x.classList.contains("pending"))`,
			map[string]string{"p": hpane, "t": hosted})
		if got := peekCount(t, op1, name, hosted); got != 1 {
			t.Fatalf("peek holds the host-sent line %d times, want once", got)
		}
		// in a native host a reload lands on the zoomed pane, not the overview; the host sets its rail again after each load
		ios.Reload(t)
		ios.Wait(t, `(a) => document.querySelector(a.b)?.value === a.t`, map[string]string{"b": hpane + ` textarea[name="message"]`, "t": other})
		ios.Eval(t, `(document.documentElement.setAttribute("data-rail", ""), true)`, new(bool))
		ios.Eval(t, `(document.querySelector(`+page.JS(hpane+" input.imgfile")+`).addEventListener("click", e => { e.preventDefault(); window.__picked = true; }),
			document.activeElement.blur(),
			document.dispatchEvent(new CustomEvent("op-host-compose", {detail: "attach"})), true)`, new(bool))
		ios.Wait(t, `(_) => window.__picked === true`, true)
		// The page tells the rail a pane is zoomed; the rail's Back zooms out as Esc does, here to the list.
		lastZoomed := `want => (window.__hostPosts || []).filter(m => m.type === "composer").at(-1)?.zoomed === want`
		ios.Wait(t, lastZoomed, true)
		ios.Eval(t, `(document.dispatchEvent(new CustomEvent("op-host-compose", {detail: "back"})), true)`, new(bool))
		ios.Wait(t, `(_) => !document.querySelector("#crumbs .back")`, true)
		ios.Wait(t, lastComposer, false)
		ios.Wait(t, lastZoomed, false)
		// On the list the rail's Settings stands in for the page's gear and opens its drawer, whose first row opens the app's own Settings sheet.
		ios.Wait(t, `(_) => !document.querySelector("#gearBtn").getClientRects().length`, true)
		// Without the rail the list's top bar is one row: the mode tabs, in place of the Workspace crumb, and the gear.
		ios.Eval(t, `(document.documentElement.removeAttribute("data-rail"), true)`, new(bool))
		ios.Wait(t, `(_) => { const kids = [...document.querySelector("header.top").children].filter(e => e.getClientRects().length).map(e => e.getBoundingClientRect());
			return getComputedStyle(document.querySelector("#crumbs")).display === "none" && !!document.querySelector("#modes").getClientRects().length &&
				!!document.querySelector("#gearBtn").getClientRects().length && kids.every(a => kids.every(b => a.top < b.bottom)); }`, true)
		ios.Eval(t, `(document.documentElement.setAttribute("data-rail", ""), true)`, new(bool))
		ios.Wait(t, `(_) => !document.querySelector("header.top").getClientRects().length &&
			(document.querySelector(".phone .card")?.getBoundingClientRect().top ?? 0) >= 8`, true)
		// Triage and Mesh fit the narrow width
		fits := `(_) => { const m = document.getElementById("modeview"); return !document.querySelector("header.top").getClientRects().length && [m, ...m.children].every(e => e.scrollWidth <= e.clientWidth); }`
		ios.Eval(t, `(document.dispatchEvent(new CustomEvent("op-host-compose", {detail: "triage"})), true)`, new(bool))
		ios.WaitSel(t, `#modeview .nylist`)
		ios.Wait(t, fits, true)
		ios.Tap(t, `#tview [data-tview="all"]`)
		ios.WaitSel(t, `#modeview .tboard`)
		ios.Wait(t, fits, true)
		ios.Wait(t, `want => (window.__hostPosts || []).filter(m => m.type === "composer").at(-1)?.mode === want`, "triage")
		ios.Eval(t, `(document.dispatchEvent(new CustomEvent("op-host-compose", {detail: "mesh"})), true)`, new(bool))
		ios.WaitSel(t, `#meshGraph`)
		ios.Wait(t, fits, true)
		ios.Eval(t, `(document.dispatchEvent(new CustomEvent("op-host-compose", {detail: "workspace"})), true)`, new(bool))
		ios.WaitSel(t, `#modes [data-mode="workspace"][aria-pressed="true"]`)
		lastSheet := `want => (window.__hostPosts || []).filter(m => m.type === "composer").at(-1)?.sheet === want`
		ios.Eval(t, `(document.dispatchEvent(new CustomEvent("op-host-compose", {detail: "settings"})), true)`, new(bool))
		ios.Wait(t, lastSheet, true)
		ios.Tap(t, "#settingsPanel #hostSettings")
		ios.Wait(t, `(_) => (window.__hostPosts || []).some(m => m.type === "openSettings") && !document.querySelector("#settingsPanel:not([data-state=closing])")`, true)
		ios.Wait(t, lastSheet, false)
		// the pinned chief joins the tree only after its node's ps; a reload still lands on it
		ios.Tap(t, `.card[data-sid="`+page.LocalHost(t, op1)+`/chief"] .chead`)
		ios.WaitSel(t, ".pane .mark")
		ios.Reload(t)
		ios.WaitSel(t, ".pane .mark")
	})
}
