// feature: Page: Pulse
// cli: topic new, topic ls, topic log, send
package shell

import (
	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
	"os"
	"path/filepath"
	"testing"
)

// selectIn selects the text of the innermost element under the root that holds exactly the given text.
const selectIn = `([root, text]) => { const e = [...document.querySelectorAll(root + " *")].filter((x) => x.textContent.trim() === text).pop(); if (!e) return false; const r = document.createRange(); r.selectNodeContents(e); const s = getSelection(); s.removeAllRanges(); s.addRange(r); document.dispatchEvent(new Event("selectionchange")); return true; }`

// quotePreview is whether the composer's quote preview holds every given text.
const quotePreview = `(want) => { const q = document.querySelector("form.pulsenew .pulsequote"); return !!q && want.every((w) => q.textContent.includes(w)); }`

// TestPulseQuote: a whole-post Quote fills the composer preview and its x drops it; a selected paragraph Quote, a typed draft and the x
// keep the draft and send a plain post; the same Quote sent opens a post whose first message carries only that paragraph, links back to
// the briefing and is answered in the new post alone; text selected in that post's lead pane offers Quote too.
func TestPulseQuote(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		file := filepath.Join(t.TempDir(), "post.md")
		if err := os.WriteFile(file, []byte("Alpha line.\n\nBravo line.\n\nCharlie line."), 0o600); err != nil {
			t.Fatal(err)
		}
		id := op1.NewTopic(t, fx.Name(t, "briefing"), "--post", file)
		t.Cleanup(func() { op1.Op(t, "topic", "done", id) })
		draft, ask := "Draft kept "+v.Name, "Can we simplify that? "+v.Name
		card := `.pulse-card[data-post="` + id + `"]`
		inPulse := `#modes [data-mode="pulse"][aria-pressed="true"]`
		out := "#crumbs .back"
		if v.IsTablet() {
			out = "#outBtn:not([disabled])"
		}
		tab := v.Open(t)
		tab.Tap(t, `#modes [data-mode="pulse"]`)
		tab.WaitSel(t, card)
		tab.Tap(t, card+` .pcmain`)
		tab.WaitText(t, card+` .pcpost`, "Charlie line.")
		tab.Tap(t, card+` [data-act="pulse-quote-post"]`)
		tab.Wait(t, quotePreview, []string{"Alpha line.", "Charlie line."})
		tab.Tap(t, `[data-act="pulse-unquote"]`)
		tab.WaitGone(t, `.pulsequote`)
		// lead waits for the post's lead, then returns it with its first user entry
		lead := func(title string) (rec topicRec, text string, quote map[string]any) {
			fx.Eventually(t, 30e9, func() bool {
				var ls struct{ Topics []topicRec }
				op1.MustOpJSON(t, &ls, "topic", "ls", "--json")
				for _, x := range ls.Topics {
					if x.Title == title && x.Lead != "" {
						rec = x
					}
				}
				return rec.ID != ""
			})
			t.Cleanup(func() { op1.Op(t, "topic", "done", rec.ID) })
			var tr struct {
				Entries []struct {
					Kind, Text string
					Quote      map[string]any
				}
			}
			// the topic records its lead before the session exists, and a transcript read of an unknown session is fatal
			fx.Eventually(t, 30e9, func() bool { _, ok := op1.Ps(t, rec.Lead); return ok })
			fx.Eventually(t, 30e9, func() bool {
				op1.PipeRPC(t, "transcript", map[string]any{"name": rec.Lead}, &tr)
				return len(tr.Entries) > 0 && tr.Entries[0].Kind == "user"
			})
			return rec, tr.Entries[0].Text, tr.Entries[0].Quote
		}
		quoteParagraph := func() {
			var ok bool
			tab.Eval(t, "("+selectIn+")("+page.JS([]string{card + " .pcpost", "Charlie line."})+")", &ok)
			if !ok {
				t.Fatal("paragraph 3 not found in the expanded card")
			}
			tab.Tap(t, `[data-act="pulse-quote"]`)
			tab.Wait(t, quotePreview, []string{"Charlie line."})
		}
		// paragraph quote, a draft, x: the draft stays; Send makes a post with no quote
		quoteParagraph()
		tab.Fill(t, `form.pulsenew textarea`, draft)
		tab.Tap(t, `[data-act="pulse-unquote"]`)
		tab.WaitGone(t, `.pulsequote`)
		tab.Wait(t, `(d) => document.querySelector("form.pulsenew textarea").value === d`, draft)
		tab.Tap(t, `form.pulsenew button[type="submit"]`)
		if _, text, q := lead(draft); text != draft || q != nil {
			t.Fatalf("post without quote: first user entry text %q quote %v", text, q)
		}
		tab.Tap(t, out)
		tab.WaitSel(t, inPulse)
		// paragraph quote sent: the new lead's first message carries only paragraph 3, tied to the briefing
		if tab.Count(t, card+` .pcpost`) == 0 {
			tab.Tap(t, card+` .pcmain`)
		}
		tab.WaitText(t, card+` .pcpost`, "Charlie line.")
		quoteParagraph()
		tab.Fill(t, `form.pulsenew textarea`, ask)
		tab.Tap(t, `form.pulsenew button[type="submit"]`)
		l2, text, q := lead(ask)
		if text != ask || q["post"] != id || q["text"] != "Charlie line." || q["n"] != float64(1) || q["from"] == "" {
			t.Fatalf("quoted post: first user entry text %q quote %v, want %q quoting %s row 1", text, q, ask, id)
		}
		tab.WaitText(t, `.msgquote`, "Charlie line.")
		pulseAnswered(t, op1, l2.ID, l2.Lead, ask)
		// the lead's answer, selected in its pane, offers Quote
		pane := `.chat:has(form.compose[data-sid="` + page.LocalHost(t, op1) + "/" + l2.Lead + `"]) .log`
		// the selection can be lost before the button shows, so select again until it does
		tab.Wait(t, `(a) => (`+selectIn+`)(a) && !!document.querySelector('[data-act="pulse-quote"]:not([hidden])')`, []string{pane, "echo: " + ask})
		tab.Tap(t, `.msgquote .quotelink`)
		tab.WaitText(t, card+` .pcpost`, "Alpha line.")
		if rows := pulseRows(t, op1, id); len(rows) != 1 {
			t.Fatalf("briefing log has %d message rows, want 1", len(rows))
		}
	})
}
