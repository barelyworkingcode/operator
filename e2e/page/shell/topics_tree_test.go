// feature: B12
// cli: topic new, topic show, topic members, topic done, send, start, stop

package shell

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

type topicRec struct {
	ID, Title, Status, Lead string
	Participants            []struct{ Session string }
}

func showTopic(t *testing.T, n *fx.Node, id string) topicRec {
	t.Helper()
	var rec topicRec
	n.MustOpJSON(t, &rec, "topic", "show", id, "--json")
	return rec
}

// topicMembers is the set of session names the page lists under a topic: the PM (placed by lead_of) and every participant of the
// local node. The topic record names a participant by its node's own name (`op1/<name>`), not `local/<name>`; a worker bound to the
// topic is still placed under it.
func topicMembers(rec topicRec) []string {
	set := map[string]bool{}
	if rec.Lead != "" {
		set[rec.Lead] = true
	}
	for _, p := range rec.Participants {
		set[p.Session[strings.LastIndex(p.Session, "/")+1:]] = true
	}
	var out []string
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// pageMembers reads the session names under the topic's row (the rows up to the next group row) and the row's own count.
const pageMembers = `(id) => {
	const kids = [...document.querySelectorAll(".nodes > *")];
	const i = kids.findIndex(r => r.classList.contains("trow") && r.dataset.topic === id);
	if (i < 0) return null;
	const names = [];
	for (let j = i + 1; j < kids.length && !kids[j].classList.contains("trow"); j++) {
		const r = kids[j].classList.contains("srow") ? kids[j] : kids[j].querySelector(".srow");
		if (r && r.dataset.sid) names.push(r.dataset.sid.split("/").pop());
	}
	return {names: names.sort(), count: Number((/(\d+) workers?/.exec(kids[i].querySelector(".tmeta").textContent) || [0, 0])[1]),
		expanded: kids[i].querySelector(".tlight").getAttribute("aria-expanded") === "true"};
}`

// TestTopicsTree: a topic made with the CLI is a row under By topic with the members the page can place, its count matching them, and the
// closed topics' search keeps the row with the fragment and drops one without it. The page's search covers Closed topics only and the
// row shows a member count and, above 0, an unread count (MERGE-CHECKLIST).
func TestTopicsTree(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		title, other := fx.Name(t, "topic"), fx.Name(t, "topic")
		id, otherID := op1.NewTopic(t, title), op1.NewTopic(t, other)
		w1, w2 := op1.Session(t), op1.Session(t)
		op1.WaitState(t, w1, "idle")
		op1.WaitState(t, w2, "idle")
		op1.MustOp(t, "send", w1, "--topic", id, "hello")

		rec := showTopic(t, op1, id)
		if rec.Title != title || rec.Status != "open" {
			t.Fatalf("topic show: %+v", rec)
		}
		want := topicMembers(rec)
		if rec.Lead == "" || !contains(want, rec.Lead) || !containsParticipant(rec, w1) {
			t.Fatalf("topic show: members %v, lead %q, participants %+v, want %s among them", want, rec.Lead, rec.Participants, w1)
		}
		// op topic members is the worker's own view of its topic.
		var mem struct {
			Members []struct{ Target, State string }
		}
		op1.MustAsWorker(t, w1, "topic", "members", "--json").JSON(t, &mem)
		if len(mem.Members) == 0 || !containsTarget(mem.Members, w1) {
			t.Fatalf("topic members lists %+v, not %s", mem.Members, w1)
		}

		tab := v.Open(t)
		tab.Tap(t, `.treesw [data-mode="topic"]`)
		row := `.nodes .trow[data-topic="` + id + `"]`
		tab.WaitSel(t, row)
		if got := tab.Text(t, row+" .tn"); got != title {
			t.Fatalf("topic row title %q, want %q", got, title)
		}
		if tab.Count(t, row+` .tlight[aria-expanded="true"]`) == 0 {
			tab.Tap(t, row+" .tlight")
		}
		tab.Wait(t, `(id) => (`+pageMembers+`)(id).expanded`, id)
		tab.Wait(t, `([id, want]) => { const m = (`+pageMembers+`)(id); return m && JSON.stringify(m.names) === JSON.stringify(want); }`, []any{id, want})
		var got struct {
			Count int
		}
		tab.Eval(t, `(`+pageMembers+`)("`+id+`")`, &got)
		if got.Count != len(want)-1 { // the lead is the PM, the rest are workers
			t.Fatalf("row worker count %d, op topic show lists %d members: %v", got.Count, len(want), want)
		}

		// The row shows the topic's unread count for the chief: absent while nothing is unread, raised by the topic's PM reporting to the
		// chief (a bound worker's send to chief reaches only its PM), and cleared by tapping the topic's title.
		if n := tab.Count(t, row+" .tunread"); n != 0 {
			t.Fatalf("fresh topic row shows %d unread marks", n)
		}
		op1.MustAsWorker(t, rec.Lead, "send", "chief", "unread for the topic")
		tab.WaitSel(t, row+" .tunread")
		if got := tab.Text(t, row+" .tunread"); got != "1" {
			t.Fatalf("topic row unread %q, want 1", got)
		}
		if got := tab.Text(t, row+" .tmeta"); !strings.Contains(got, strconv.Itoa(len(want)-1)+" worker") {
			t.Fatalf("row meta %q after the unread message, want %d worker(s)", got, len(want)-1)
		}
		tab.Tap(t, row+" .ttitle")
		tab.Wait(t, `(row) => !document.querySelector(row + " .tunread")`, row)
		// The tap zoomed into the lead's window, which hides the tree on the phone; zoom back out before the next steps.
		if tab.Count(t, "button.back") > 0 {
			tab.Tap(t, "button.back")
		}

		// No topic shows a "No topic · N" label without a count badge, and w2, which has no topic, is an idle row under it.
		tab.WaitSel(t, `.nodes .tnone .tsublbl`)
		if got := tab.Text(t, `.nodes .tnone .tsublbl`); !regexp.MustCompile(`(?i)^No topic · \d+ session`).MatchString(got) {
			t.Fatalf("No topic label %q, want No topic · N", got)
		}
		if tab.Count(t, `.nodes .tnone .tcount`) != 0 {
			t.Fatal("No topic shows a count badge")
		}
		if tab.Count(t, `.nodes .srow.tnone-row`) == 0 {
			tab.Tap(t, `.nodes .tnone .tcaret`)
		}
		tab.WaitSel(t, `.nodes .srow.tnone-row`)
		tab.Wait(t, `(w) => { const r = document.querySelector('.nodes .srow.tnone-row[data-sid$="/' + w + '"] .tmeta'); return !!r && r.textContent.startsWith("idle · "); }`, w2)

		// A done topic sits in one Closed group, folded; its ended worker and an ended session with no topic are inside Closed under
		// Ended; No topic holds none of this test's ended sessions.
		op1.MustOp(t, "stop", w2)
		for _, d := range []string{id, otherID} {
			op1.MustOp(t, "topic", "done", d)
		}
		for _, w := range []string{w1, w2} {
			fx.Eventually(t, 30*time.Second, func() bool {
				row, ok := op1.Ps(t, w)
				return ok && (row.State == "exited" || row.State == "dead")
			})
		}
		tab.WaitSel(t, `.nodes .treeclosed`)
		if got := tab.Text(t, `.nodes .treeclosed .tsublbl`); !regexp.MustCompile(`(?i)^Closed · \d+ topic`).MatchString(got) {
			t.Fatalf("Closed label %q, want Closed · N", got)
		}
		if tab.Count(t, `.nodes .treeclosed .tcount`) != 0 {
			t.Fatal("Closed shows a count badge")
		}
		if tab.Count(t, `.nodes .treeclosed .tcaret[aria-expanded="false"]`) != 1 {
			t.Fatal("Closed is not one folded group")
		}
		tab.Tap(t, `.nodes .treeclosed .tcaret`)
		tab.WaitSel(t, `.nodes [data-group="closed:ended"]`)
		if tab.Count(t, `.nodes [data-group="closed:ended"] .tcaret[aria-expanded="false"]`) != 1 {
			t.Fatal("Ended is not folded")
		}
		tab.Tap(t, `.nodes [data-group="closed:ended"] .tcaret`)
		for _, w := range []string{w1, w2} {
			tab.Wait(t, `(w) => (`+groupOf+`)(w).found === "closed:ended"`, w)
		}
		// No topic holds none of this test's ended sessions: asserted on its own rows only, as other tests end sessions at the same time.
		for _, w := range []string{w1, w2} {
			tab.Wait(t, `(w) => !(`+groupOf+`)("").none.includes(w)`, w)
		}

		// Closed topics are the ones the search covers.
		frag := strings.TrimPrefix(title, "topic-")
		tab.WaitSel(t, `.nodes .treesearch input`)
		tab.Fill(t, `.nodes .treesearch input`, frag)
		tab.WaitSel(t, `.nodes .tclosed[data-topic="`+id+`"]`)
		tab.Wait(t, `(id) => !document.querySelector('.nodes .tclosed[data-topic="' + id + '"]')`, otherID)
	})
}

// groupOf names the group row (`data-group` or `data-topic`) that a session row sits under, and lists the sessions under the No topic row.
const groupOf = `(name) => {
	const kids = [...document.querySelectorAll(".nodes > *")];
	let head = "", none = [], found = "";
	for (const k of kids) {
		if (k.classList.contains("trow")) head = k.dataset.group || k.dataset.topic || "";
		const r = k.classList.contains("srow") ? k.closest(".srow") : k.querySelector(".srow");
		if (!r || !r.dataset.sid) continue;
		if (head === "none") none.push(r.dataset.sid.split("/").pop());
		if (r.dataset.sid.endsWith("/" + name)) found = head;
	}
	return {found, none};
}`

func contains(a []string, s string) bool {
	for _, x := range a {
		if x == s {
			return true
		}
	}
	return false
}

func containsTarget(ms []struct{ Target, State string }, name string) bool {
	for _, m := range ms {
		if strings.HasSuffix(m.Target, "/"+name) {
			return true
		}
	}
	return false
}

func containsParticipant(rec topicRec, name string) bool {
	for _, p := range rec.Participants {
		if strings.HasSuffix(p.Session, "/"+name) {
			return true
		}
	}
	return false
}
