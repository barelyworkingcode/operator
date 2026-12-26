// feature: Page: Pulse
// cli: topic new, topic ls, topic show, topic log, project create, stop, ps, send

package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// pulseRow is one row of `op topic log --json`.
type pulseRow struct {
	N           int    `json:"n"`
	Kind        string `json:"kind"`
	From        string `json:"from"`
	FromSession string `json:"from_session"`
	Text        string `json:"text"`
}

func pulseRows(t *testing.T, n *fx.Node, id string) []pulseRow {
	t.Helper()
	var rows []pulseRow
	for _, line := range strings.Split(strings.TrimSpace(n.Op(t, "topic", "log", id, "--json").Stdout), "\n") {
		var r pulseRow
		if json.Unmarshal([]byte(line), &r) == nil && r.Kind == "message" {
			rows = append(rows, r)
		}
	}
	return rows
}

// pulseAnswered waits for the owner's text in the topic log followed by a higher-numbered reply "echo: <text>" from the lead, and
// returns the owner row's number.
func pulseAnswered(t *testing.T, n *fx.Node, id, lead, text string) int {
	t.Helper()
	var at int
	fx.Eventually(t, 30e9, func() bool {
		owner := 0
		for _, r := range pulseRows(t, n, id) {
			if r.From == "operator" && r.Text == text {
				owner = r.N
			}
			if owner > 0 && r.N > owner && r.FromSession == lead && r.Text == "echo: "+text {
				at = owner
				return true
			}
		}
		return false
	})
	return at
}

// paneOrder is whether the lead pane's transcript shows the first text and, after it, the second.
const paneOrder = `([sid, a, b]) => { const f = document.querySelector('form.compose[data-sid="' + sid + '"]'); const l = f && f.closest(".chat")?.querySelector(".log"); const x = l ? l.textContent : ""; const i = x.indexOf(a); return i >= 0 && x.indexOf(b) > i; }`

// postOrder is whether the first post card is above the second in the feed.
const postOrder = `([a, b]) => { const c = [...document.querySelectorAll(".pulse-card")].map((x) => x.dataset.post); return c.indexOf(a) >= 0 && c.indexOf(a) < c.indexOf(b); }`

// actOrder is whether the first Activity row to hold each text comes in the order given, newest first.
const actOrder = `(toks) => { const t = [...document.querySelectorAll(".pulse-act")].map((r) => r.textContent); const at = toks.map((k) => t.findIndex((x) => x.includes(k))); return at[0] >= 0 && at.every((x, i) => i == 0 || x > at[i - 1]); }`

// TestPulse: Pulse's + makes a post whose lead answers after the owner's own text; an issue topic's lead answers in its own pane; a reply
// bumps a card above a newer topic and Back returns to Pulse; a lead-less --post card expands in place and its reply opens a lead pane; a
// pane replying to a stopped lead starts it again; Activity lists the test's messages newest first and a tap opens the post; Archive hides
// a card across reload in Archived and Unarchive returns it to Posts.
func TestPulse(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		host := page.LocalHost(t, op1)
		textA := "What is on today? " + v.Name
		textB, textC := fx.Name(t, "pulse-b-text"), fx.Name(t, "pulse-c")
		replyA, replyC, again := fx.Name(t, "reply-a"), fx.Name(t, "reply-c"), fx.Name(t, "again")

		pane := func(lead string) string { return `form.compose[data-sid="` + host + "/" + lead + `"]` }
		out := "#crumbs .back"
		if v.IsTablet() {
			out = "#outBtn:not([disabled])"
		}
		inPulse := `#modes [data-mode="pulse"][aria-pressed="true"]`

		tab := v.Open(t)
		tab.Tap(t, `#modes [data-mode="pulse"]`)
		tab.WaitSel(t, inPulse)

		// + , text, Send: a card, and the lead answers after the owner's own text, in the log and in the pane
		tab.Tap(t, `[data-act="pulse-new"]`)
		tab.Fill(t, `form.pulsenew textarea`, textA)
		tab.Tap(t, `form.pulsenew button[type="submit"]`)
		var a topicRec
		fx.Eventually(t, 30e9, func() bool {
			var ls struct{ Topics []topicRec }
			op1.MustOpJSON(t, &ls, "topic", "ls", "--json")
			for _, x := range ls.Topics {
				if x.Title == textA && x.Lead != "" {
					a = x
					return true
				}
			}
			return false
		})
		t.Cleanup(func() { op1.Op(t, "topic", "done", a.ID) })
		if first := pulseAnswered(t, op1, a.ID, a.Lead, textA); first != 1 {
			t.Fatalf("topic %s: the owner's opening text is row %d, want 1", a.ID, first)
		}
		tab.Wait(t, paneOrder, []string{host + "/" + a.Lead, textA, "echo: " + textA})
		tab.Shot(t, "lead-pane")
		op1.WaitState(t, a.Lead, "idle")
		tab.Tap(t, out)
		tab.WaitSel(t, inPulse)
		tab.WaitSel(t, ".pulsepend:empty")
		tab.Shot(t, "feed")

		// B is an issue topic made after A, so it is above A until A is replied to
		proj := fx.Name(t, "pulse-proj")
		op1.MustOp(t, "project", "create", proj, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude", "--git-url", "https://github.com/acme/widgets.git")
		t.Cleanup(func() { op1.Op(t, "project", "rm", proj) })
		var b topicRec
		op1.MustOpJSON(t, &b, "topic", "new", fx.Name(t, "pulse-b"), "--project", proj, "--workflow", "fix", "--issue", "2530", "--json")
		t.Cleanup(func() { op1.Op(t, "topic", "done", b.ID) })
		op1.WaitState(t, b.Lead, "idle")
		tab.WaitSel(t, `.pulse-card[data-post="`+b.ID+`"]`)
		tab.Wait(t, postOrder, []string{b.ID, a.ID})

		// a reply in A's pane, then Back: A is above B and shows its posted and updated times
		card := `.pulse-card[data-post="` + a.ID + `"]`
		tab.Tap(t, card+` .pcmain`)
		send(t, tab, host+"/"+a.Lead, replyA)
		pulseAnswered(t, op1, a.ID, a.Lead, replyA)
		tab.Tap(t, out)
		tab.WaitSel(t, inPulse)
		tab.Wait(t, postOrder, []string{a.ID, b.ID})
		tab.WaitSel(t, card+` time.pccreated`)
		tab.WaitSel(t, card+` time.pcupdated`)

		// read marks: B, never opened, is bold; A, bumped while its pane was open, is read once Back returns to Pulse
		bCard := `.pulse-card[data-post="` + b.ID + `"]`
		tab.WaitSel(t, bCard+`[data-unread]`)
		tab.WaitSel(t, card+`:not([data-unread])`)

		// B's lead answers in B's own pane and not in A's
		tab.Tap(t, bCard+` .pcmain`)
		send(t, tab, host+"/"+b.Lead, textB)
		pulseAnswered(t, op1, b.ID, b.Lead, textB)
		tab.Wait(t, paneOrder, []string{host + "/" + b.Lead, textB, "echo: " + textB})
		for _, r := range pulseRows(t, op1, a.ID) {
			if strings.Contains(r.Text, textB) {
				t.Fatalf("A's log holds B's text: %+v", r)
			}
		}
		tab.Tap(t, out)
		tab.WaitSel(t, inPulse)
		tab.WaitSel(t, bCard+`:not([data-unread])`)
		// Back marks B read until a topic list begun after the return lands; a close sent before that would be marked read too
		tab.Wait(t, `([id]) => pulseReading !== id`, []string{b.ID})

		// closing B bumps it: bold again, with the Done badge
		op1.MustOp(t, "topic", "done", b.ID)
		tab.WaitSel(t, bCard+`[data-status="done"][data-unread] .pcdone`)

		// a --post topic has no lead: its card expands in place with the post text and a reply box; Send opens the new lead's pane
		file := filepath.Join(t.TempDir(), "post.md")
		if err := os.WriteFile(file, []byte(textC), 0o600); err != nil {
			t.Fatal(err)
		}
		cID := op1.NewTopic(t, fx.Name(t, "pulse-post"), "--post", file)
		cCard := `.pulse-card[data-post="` + cID + `"]`
		tab.WaitSel(t, cCard)
		tab.Tap(t, cCard+` .pcmain`)
		tab.WaitText(t, cCard+` .pcpost`, textC)
		tab.Fill(t, cCard+` .pulseform textarea[name=pulse]`, replyC)
		tab.Shot(t, "post-expanded")
		tab.Tap(t, cCard+` .pulseform button[type="submit"]`)
		var cLead string
		fx.Eventually(t, 30e9, func() bool { cLead = showTopic(t, op1, cID).Lead; return cLead != "" })
		tab.WaitSel(t, pane(cLead)+` textarea[name=message]`)
		tab.Tap(t, out)
		tab.WaitSel(t, inPulse)

		// A's lead is stopped: its pane still takes a reply, which starts the lead again and is answered after it
		op1.MustOp(t, "stop", a.Lead)
		op1.WaitState(t, a.Lead, "exited")
		tab.Tap(t, card+` .pcmain`)
		tab.WaitSel(t, pane(a.Lead)+` textarea[name=message]:not([disabled])`)
		send(t, tab, host+"/"+a.Lead, again)
		pulseAnswered(t, op1, a.ID, a.Lead, again)
		op1.WaitState(t, a.Lead, "idle")
		tab.Wait(t, paneOrder, []string{host + "/" + a.Lead, again, "echo: " + again})
		tab.Tap(t, out)
		tab.WaitSel(t, inPulse)

		// @ in the + box lists a project and shows it in blue; Send starts the project's worker in its pane, without the token, and
		// a reply after the worker stopped resumes it
		dproj := fx.Name(t, "pulse-at")
		op1.MustOp(t, "project", "create", dproj, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude")
		t.Cleanup(func() { op1.Op(t, "project", "rm", dproj) })
		textD, againD := fx.Name(t, "run-my-check"), fx.Name(t, "again-d")
		box := `form.pulsenew textarea`
		tab.Tap(t, `[data-act="pulse-new"]`)
		tab.Fill(t, box, "@"+dproj[:len("pulse-at")])
		tab.Tap(t, `form.pulsenew .pulseat button[data-project="`+dproj+`"]`)
		tab.Wait(t, `(a) => document.querySelector(a[0]).value === a[1]`, []string{box, "@" + dproj + " "})
		tab.Fill(t, box, "@"+dproj+" "+textD)
		tab.WaitText(t, `form.pulsenew .pulsehl span.pat`, "@"+dproj)
		tab.Shot(t, "at-project")
		tab.Tap(t, `form.pulsenew button[type="submit"]`)
		var d struct{ ID, Project, Lead string }
		fx.Eventually(t, 30e9, func() bool {
			var ls struct {
				Topics []struct{ ID, Project, Lead string }
			}
			op1.MustOpJSON(t, &ls, "topic", "ls", "--json")
			for _, x := range ls.Topics {
				if x.Project == dproj && x.Lead != "" {
					d = x
					return true
				}
			}
			return false
		})
		t.Cleanup(func() { op1.Op(t, "topic", "done", d.ID) })
		if row := op1.MustPsRow(t, d.Lead, "local"); row.Role != "worker" || row.Project != dproj {
			t.Fatalf("@%s post: lead row %+v, want a worker of the project", dproj, row)
		}
		tab.Wait(t, paneOrder, []string{host + "/" + d.Lead, textD, "echo: " + textD})
		op1.WaitState(t, d.Lead, "idle")
		op1.MustOp(t, "stop", d.Lead)
		op1.WaitState(t, d.Lead, "exited")
		send(t, tab, host+"/"+d.Lead, againD)
		tab.Wait(t, paneOrder, []string{host + "/" + d.Lead, againD, "echo: " + againD})
		tab.Tap(t, out)
		tab.WaitSel(t, inPulse)

		// Activity lists the test's messages newest first; a tap on A's row opens A's pane
		tab.Tap(t, `[data-act="pulse-activity"]`)
		row := `.pulse-act[data-post="` + a.ID + `"]`
		tab.WaitSel(t, row)
		tab.Shot(t, "activity")
		tab.Wait(t, actOrder, []string{"echo: " + again, "echo: " + textB, "echo: " + replyA, "echo: " + textA})
		tab.Tap(t, row)
		tab.WaitSel(t, pane(a.Lead)+` textarea[name=message]`)

		// Archive removes A from Posts, persists across reload in Archived, and Unarchive returns it to Posts
		tab.Tap(t, `#modes [data-mode="pulse"]`)
		tab.Tap(t, `[data-act="pulse-feed"]`)
		tab.Tap(t, card+` [data-act="pulse-archive"]`)
		tab.WaitGone(t, card)
		tab.Reload(t)
		tab.WaitSel(t, `#modes [data-mode="pulse"]`)
		tab.Tap(t, `#modes [data-mode="pulse"]`)
		tab.Tap(t, `[data-act="pulse-archived"]`)
		tab.WaitSel(t, card)
		tab.Tap(t, card+` [data-act="pulse-unarchive"]`)
		tab.Tap(t, `[data-act="pulse-feed"]`)
		tab.WaitSel(t, card)

		if got := showTopic(t, op1, a.ID); got.Status != "open" || got.Lead != a.Lead {
			t.Fatalf("topic %s after the page run: %+v, want open with lead %s", a.ID, got, a.Lead)
		}
	})
}
