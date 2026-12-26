// feature: C15
// cli: ask, answer, stop, ps, send, topic new, topic show, questions

package shell

import (
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// visibleJS is true when the selector matches an element that is laid out and not hidden.
const visibleJS = `(s) => { const e = document.querySelector(s); return !!e && e.getClientRects().length > 0 && getComputedStyle(e).visibility !== "hidden"; }`

// TestTriageBoard: Triage opens on Needs you, each question under the open topic that holds its session. Answering one from there and
// going Back returns to Needs you without that line. All work lists each session in the column its state names (idle, busy, needs you,
// completed), the mode switch leaves the saved look alone, a card moves when the node's state changes with no reload, tapping a card opens
// that session zoomed in Workspace, and Zoom out (Back on the phone) returns to Triage.
func TestTriageBoard(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		host := page.LocalHost(t, op1)
		idle, busy, needs, done, other := op1.Session(t), op1.Session(t), op1.Session(t), op1.Session(t), op1.Session(t)
		for _, n := range []string{idle, busy, needs, done, other} {
			op1.WaitState(t, n, "idle")
		}
		topicA, topicB := op1.NewTopic(t, fx.Name(t, "ta")), op1.NewTopic(t, fx.Name(t, "tb"))
		for _, b := range [][2]string{{needs, topicA}, {other, topicB}} {
			op1.MustOp(t, "send", b[0], "--topic", b[1], "hello")
			op1.WaitState(t, showTopic(t, op1, b[1]).Lead, "idle")
			op1.WaitState(t, b[0], "idle")
		}
		op1.Hold(t, busy)
		op1.MustAsWorker(t, needs, "ask", "which-"+needs+"?", "--no-forward")
		op1.MustAsWorker(t, other, "ask", "which-"+other+"?", "--rec", "yes", "--no-forward")
		op1.WaitState(t, needs, "needs-you")
		op1.WaitState(t, other, "needs-you")
		op1.MustOp(t, "stop", done)
		op1.WaitState(t, done, "exited")

		tab := v.Open(t)
		// seed a stored picture (a data:image/jpeg URL) where the page keeps it, before the page reads it
		tab.Eval(t, `new Promise((res, rej) => {
			const put = (db) => { const w = db.transaction("backdrop", "readwrite");
				w.objectStore("backdrop").put("data:image/jpeg;base64,/9j/4AAQSkZJRgABAQEASABIAAD/2wBDAP/Z", "image");
				w.oncomplete = () => { db.close(); res(true); }; w.onerror = () => rej(w.error); };
			const open = (version) => { const r = indexedDB.open("op-page", version);
				r.onupgradeneeded = () => { if (!r.result.objectStoreNames.contains("backdrop")) r.result.createObjectStore("backdrop"); };
				r.onerror = () => rej(r.error);
				r.onsuccess = () => { const db = r.result; if (db.objectStoreNames.contains("backdrop")) return put(db); const v = db.version + 1; db.close(); open(v); }; };
			open();
		})`, new(bool))
		const prefs = `{"backdrop":"custom"}`
		tab.SetStorage(t, "op-page-prefs", prefs)
		tab.Reload(t)
		tab.WaitSel(t, `div#backdrop[data-kind="custom"]`)
		tab.Settled(t)
		tab.WaitSel(t, `#modes [data-mode="workspace"][aria-pressed="true"]`)
		tab.Eval(t, `(window.__bd = document.getElementById("backdrop"), true)`, new(bool))

		card := func(col, name string) string {
			return `.tcol[data-col="` + col + `"] .tcard[data-sid="` + host + "/" + name + `"]`
		}
		// the zoomed session's way out: Zoom out on the tablet, Back on the phone
		out := "#crumbs .back"
		if v.IsTablet() {
			out = "#outBtn:not([disabled])"
		}
		row := func(topic, name string) string {
			return `.nylist .nygroup[data-topic="` + topic + `"] .nyitem[data-sid="` + host + "/" + name + `"]`
		}
		tab.Tap(t, `#modes [data-mode="triage"]`)
		tab.WaitSel(t, `#modes [data-mode="triage"][aria-pressed="true"]`)
		tab.WaitSel(t, `#tview [data-tview="needs"][aria-pressed="true"]`)
		tab.WaitSel(t, row(topicA, needs))
		tab.WaitSel(t, row(topicB, other))

		// answer one from Needs you, then Back to the queue
		tab.Tap(t, row(topicB, other))
		tab.WaitSel(t, `#modes [data-mode="workspace"][aria-pressed="true"]`)
		pane := `#ws .pane[data-id="p:` + host + "/" + other + `"]`
		tab.Wait(t, visibleJS, pane)
		tab.Tap(t, pane+" .qbar .qitem.open .btn.primary")
		fx.Eventually(t, 30*time.Second, func() bool {
			d := questionsOf(t, op1, other)
			return len(d.Questions) == 1 && d.Questions[0].State == "answered"
		})
		tab.Tap(t, out)
		tab.WaitSel(t, `#modes [data-mode="triage"][aria-pressed="true"]`)
		tab.WaitSel(t, `#tview [data-tview="needs"][aria-pressed="true"]`)
		tab.WaitGone(t, row(topicB, other))
		tab.WaitSel(t, row(topicA, needs))

		tab.Tap(t, `#tview [data-tview="all"]`)
		tab.WaitSel(t, `#tview [data-tview="all"][aria-pressed="true"]`)
		for col, name := range map[string]string{"idle": idle, "busy": busy, "needs": needs, "done": done} {
			tab.WaitSel(t, card(col, name))
		}

		// switching mode leaves the saved look and the backdrop element alone
		tab.Tap(t, `#modes [data-mode="workspace"]`)
		tab.WaitSel(t, `#modes [data-mode="workspace"][aria-pressed="true"]`)
		tab.Tap(t, `#modes [data-mode="triage"]`)
		tab.WaitSel(t, card("needs", needs))
		var look struct {
			Prefs string
			Same  bool
		}
		tab.Eval(t, `({Prefs: localStorage.getItem("op-page-prefs"), Same: window.__bd === document.getElementById("backdrop") && window.__bd.dataset.kind === "custom"})`, &look)
		if look.Prefs != prefs || !look.Same {
			t.Fatalf("after Triage and back: prefs %q, same custom backdrop %v", look.Prefs, look.Same)
		}

		// an answer moves the card with no reload
		op1.MustOp(t, "answer", needs, "latest", "yes")
		tab.WaitSel(t, card("idle", needs))
		tab.WaitGone(t, card("needs", needs))

		tab.Tap(t, card("idle", needs))
		tab.WaitSel(t, `#modes [data-mode="workspace"][aria-pressed="true"]`)
		tab.Wait(t, visibleJS, `#ws .pane[data-id="p:`+host+"/"+needs+`"]`)
		// the card opened its session zoomed; Zoom out (on the phone, Back) returns to Triage
		tab.Tap(t, out)
		tab.WaitSel(t, `#modes [data-mode="triage"][aria-pressed="true"]`)
		tab.WaitSel(t, card("idle", needs))
	})
}
