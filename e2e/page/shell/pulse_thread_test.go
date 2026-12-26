// feature: Page: Pulse
// cli: topic new, topic log, send
package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// workerReplies is the texts of the topic's reply rows from the worker, oldest first.
func workerReplies(t *testing.T, n *fx.Node, id, worker string) (texts []string) {
	t.Helper()
	for _, r := range pulseRows(t, n, id) {
		if strings.HasSuffix(r.FromSession, "/"+worker) {
			texts = append(texts, r.Text)
		}
	}
	return texts
}

// rowLetters is whether, for each [selector, text, letter], the first pane row holding the text has that one avatar letter.
const rowLetters = `([pane, ...rows]) => rows.every(([sel, text, letter]) => { const r = [...document.querySelectorAll(pane + " .log > " + sel)].find((x) => x.textContent.includes(text)); const a = r ? r.querySelectorAll(".avatar") : []; return a.length === 1 && a[0].textContent === letter; })`

// avatarsFit is whether every message row in the pane has one avatar, inside the log and left of the row's content, and no row's content overflows it.
const avatarsFit = `(pane) => { const log = document.querySelector(pane + " .log"), l = log.getBoundingClientRect(), rows = [...log.querySelectorAll(':scope > .msg, :scope > .feedfold[data-kind="inbound"]')];
	return rows.length > 0 && rows.every((r) => { const a = r.querySelectorAll(".avatar"); if (a.length !== 1) return false; const c = a[0].getBoundingClientRect(), next = a[0].nextElementSibling.getBoundingClientRect();
		return c.width > 0 && c.left >= l.left && c.right <= l.right && c.right <= next.left && r.scrollHeight <= r.clientHeight + 1; }); }`

// TestPulseThread: a worker bound to a post speaks in the post's PM pane as a participant row whose [...] shows the turn's entries; the
// card preview names the worker and the card stays below a newer post; "@<worker> ..." typed in the PM pane reaches the worker, which
// answers in the pane, and the PM takes no turn; the badge opens the worker's pane; each row in the PM pane, the worker's message
// to the PM and its reply included, has its sender's letter avatar, and the worker's pane has none; a killed worker keeps its agent's name. The post's project is on Azure DevOps: #7 in the worker's row links to its work item.
func TestPulseThread(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		host := page.LocalHost(t, op1)
		proj := fx.Name(t, "thread")
		op1.MustOp(t, "project", "create", proj, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude", "--git-url", "https://dev.azure.com/acme/app/_git/app")
		t.Cleanup(func() { op1.Op(t, "project", "rm", proj) })
		a := showTopic(t, op1, op1.NewTopic(t, fx.Name(t, "thread-a"), "--project", proj))
		b := op1.NewTopic(t, fx.Name(t, "thread-b"))
		agent := fx.Name(t, "planner")
		adir := filepath.Join(op1.Home, ".op", "agents", agent)
		if err := os.MkdirAll(adir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(adir) })
		if err := os.WriteFile(filepath.Join(adir, "agent.md"), []byte("---\nformat: 1\nname: "+agent+"\ndescription: Test agent\n---\n# Test planner\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		w := op1.Session(t, fx.Flags("--agent", agent))
		op1.WaitState(t, w, "idle")
		in := fx.Name(t, "ping") + " #7 " + strings.Repeat("long ", 110) + "end"
		op1.MustOp(t, "send", w, "--topic", a.ID, in)
		var reply string
		fx.Eventually(t, 30e9, func() bool {
			if rs := workerReplies(t, op1, a.ID, w); len(rs) > 0 {
				reply = rs[len(rs)-1]
			}
			return reply != ""
		})
		op1.WaitState(t, w, "idle")

		card := `.pulse-card[data-post="` + a.ID + `"]`
		pm := host + "/" + a.Lead
		pane := `.chat:has(form.compose[data-sid="` + pm + `"])`
		tab := v.Open(t)
		tab.Tap(t, `#modes [data-mode="pulse"]`)
		tab.WaitSel(t, card)
		tab.Wait(t, postOrder, []string{b, a.ID})
		preview := tab.Text(t, card+" .pcpreview")
		if preview != agent+": "+reply {
			t.Fatalf("card preview %q, want %s: %s", preview, agent, reply)
		}

		// the worker's turn is a participant row badged with the worker; [...] shows its input, then its answer
		tab.Tap(t, card+" .pcmain")
		row := pane + ` .msg.part:has([data-act="part-more"])`
		tab.WaitText(t, row, reply[:200])
		tab.WaitSel(t, row+` .parttext a.issueref[href="https://dev.azure.com/acme/app/_workitems/edit/7"]`)
		full := row + ` [data-act="part-full"]`
		if got, txt := tab.Text(t, full), tab.Text(t, row+" .parttext"); got != "Show more" || strings.Contains(txt, "long end") {
			t.Fatalf("long reply not collapsed: toggle %q, text %q", got, txt)
		}
		tab.Tap(t, full)
		tab.WaitText(t, row, reply)
		if got := tab.Text(t, full); got != "Show less" {
			t.Fatalf("toggle %q, want Show less", got)
		}
		if got := tab.Text(t, row+" button.partbadge"); got != agent {
			t.Fatalf("badge %q, want %q", got, agent)
		}
		tab.Shot(t, "participant-row")
		tab.Tap(t, row+` [data-act="part-more"]`)
		tab.Wait(t, `([sel, inp, out]) => { const x = document.querySelector(sel)?.textContent || ""; return x.indexOf(inp) >= 0 && x.indexOf(inp) < x.indexOf(out); }`, []string{pane + " .partwork", in, reply})
		tab.Shot(t, "participant-work")

		// @<worker> reaches the worker: the pane shows the owner's question and the worker's answer, and the PM answers nothing
		ask := "@" + w + " what changed?"
		send(t, tab, pm, ask)
		tab.Wait(t, `([sel, ask, out]) => { const r = [...document.querySelectorAll(sel + " .msg.part")].map((x) => x.textContent); return r.some((x) => x.includes("you") && x.includes(ask) && !x.includes(out)) && r.some((x) => x.includes(out)); }`, []string{pane, ask, "echo: " + ask})
		for _, r := range pulseRows(t, op1, a.ID) {
			if r.FromSession == a.Lead && strings.Contains(r.Text, "what changed?") {
				t.Fatalf("the PM answered the @%s text: %+v", w, r)
			}
		}

		tab.Wait(t, rowLetters, []any{pane, []string{".msg.part", reply, "P"}, []string{".msg.part", ask, "O"}})
		tab.Wait(t, avatarsFit, pane)
		tab.Shot(t, "avatars")

		// the badge opens the worker's pane, where no row has an avatar
		tab.Tap(t, row+" button.partbadge")
		tab.WaitSel(t, `form.compose[data-sid="`+host+"/"+w+`"] textarea[name=message]`)
		tab.Wait(t, `([pane, ask]) => { const p = document.querySelector(pane); return !!p && p.textContent.includes("echo: " + ask) && !p.querySelector(".avatar"); }`,
			[]string{`.chat:has(form.compose[data-sid="` + host + "/" + w + `"])`, ask})

		// the worker's message to its PM is a folded row that the PM answers
		op1.WaitState(t, w, "idle")
		done := fx.Name(t, "DONE")
		op1.MustAsWorker(t, w, "send", "chief", done)
		tab.OpenPane(t, pm)
		tab.Wait(t, rowLetters, []any{pane, []string{`.feedfold[data-kind="inbound"]`, done, "P"}, []string{".msg:not(.part)", done, "C"}})

		// the worker keeps its agent's name once it is killed
		op1.MustOp(t, "kill", w)
		tab.Wait(t, `(id) => !S[id]`, host+"/"+w)
		tab.WaitSel(t, row+` .avatar[aria-label="`+agent+`"]`)
		if got := tab.Text(t, row+" button.partbadge"); got != agent {
			t.Fatalf("badge of a killed worker %q, want %q", got, agent)
		}
	})
}
