// feature: C10
// cli: send, wait

package frontend

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// journalSay has the stand-in say each text as one assistant message and waits until op's peek shows the last.
func journalSay(t *testing.T, op1 *fx.Node, name string, texts []string) {
	t.Helper()
	var lines []string
	for _, x := range texts {
		b, _ := json.Marshal(x)
		lines = append(lines, fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":%s}]}}`, b))
	}
	path := filepath.Join(t.TempDir(), "journal")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := op1.Op(t, "send", name, "standin journal "+path); r.Exit != 0 {
		t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	last := texts[len(texts)-1]
	fx.Eventually(t, 30*time.Second, func() bool {
		r := op1.Op(t, "peek", name, "-n", "1000", "--json")
		return r.Exit == 0 && strings.Contains(r.Stdout, last)
	})
	op1.WaitState(t, name, "idle")
}

func lines(prefix string, n int) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("%s line %02d", prefix, i))
	}
	return out
}

// openSessions saves ids as the open set: cards on the phone, panes on the tablet.
func openSessions(t *testing.T, v *page.View, tab *page.Tab, ids ...string) {
	t.Helper()
	if v.Touch {
		openCards(t, tab, ids...)
		return
	}
	openPanes(t, tab, ids...)
}

// logPos is a log's scroll geometry.
type logPos struct{ Top, Max int }

func readPos(t *testing.T, tab *page.Tab, log string) logPos {
	t.Helper()
	var p logPos
	tab.Eval(t, `(() => { const l = document.querySelector(`+"`"+log+"`"+`); return {Top: Math.round(l.scrollTop), Max: l.scrollHeight - l.clientHeight}; })()`, &p)
	return p
}

// TestJumpToLatest: a log scrolled up shows Jump to latest with the count of lines that arrived since; a tap returns to the bottom and
// clears the count. Each session keeps its own scroll position when the reader moves to another and back.
func TestJumpToLatest(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		a, b := op1.Session(t), op1.Session(t)
		op1.WaitState(t, a, "idle")
		op1.WaitState(t, b, "idle")
		pa, pb := fx.Name(t, "a"), fx.Name(t, "b")
		journalSay(t, op1, a, lines(pa, 40))
		journalSay(t, op1, b, lines(pb, 40))
		host := localHost(t, op1)
		ida, idb := host+"/"+a, host+"/"+b

		tab := v.Open(t)
		openSessions(t, v, tab, ida, idb)
		paneOf := func(id string) string {
			if v.Touch {
				return ".pane"
			}
			return `.pane[data-sid="` + id + `"]`
		}
		settleLog := func(id string) {
			tab.Wait(t, `(s) => { const l = document.querySelector(s), last = l && l.lastElementChild; return l && !(last && last.classList.contains("tool") && last.textContent.trim() === "working…"); }`, paneOf(id)+" .log")
			tab.Settled(t)
		}
		show := func(id string) {
			if v.Touch {
				tab.Tap(t, `.card[data-sid="`+id+`"] .chead`)
			}
			tab.WaitText(t, paneOf(id)+" .log", map[bool]string{true: pa, false: pb}[id == ida]+" line 39")
			settleLog(id)
		}
		scrollTo := func(id string, top int) {
			tab.Eval(t, `(() => { const l = document.querySelector(`+"`"+paneOf(id)+" .log`"+`); l.scrollTop = `+fmt.Sprint(top)+`; return true; })()`, new(bool))
		}
		jump := func(id string) string { return paneOf(id) + " .jump" }

		show(ida)
		la := paneOf(ida) + " .log"
		tab.Wait(t, `(s) => { const l = document.querySelector(s); return l.scrollHeight > l.clientHeight * 2 && l.scrollTop >= l.scrollHeight - l.clientHeight - 2; }`, la)
		if p := readPos(t, tab, la); p.Max < 200 {
			t.Fatalf("the log does not scroll (max %d): not enough lines", p.Max)
		}
		tab.Wait(t, `(s) => document.querySelector(s).hidden`, jump(ida))

		// scroll up; the button shows with no count yet
		scrollTo(ida, 0)
		tab.Wait(t, `(s) => !document.querySelector(s).hidden`, jump(ida))
		tab.Wait(t, `(s) => document.querySelector(s).hidden`, jump(ida)+" .jbadge")
		var before int
		tab.Eval(t, `(() => { const t = T[`+"`"+ida+"`"+`]; return (t.first || 0) + t.entries.length; })()`, &before)

		// new lines arrive while the reader is up
		const added = 3
		journalSay(t, op1, a, lines(pa+" new", added))
		tab.Wait(t, `(a) => { const t = T[a[0]], b = document.querySelector(a[1]); return (t.first || 0) + t.entries.length >= a[2] + a[3] && !b.hidden && b.textContent.trim() === String((t.first || 0) + t.entries.length - a[2]); }`, []any{ida, jump(ida) + " .jbadge", before, added})
		settleLog(ida)
		var counts struct{ Count, Total int }
		tab.Eval(t, `(() => { const t = T[`+"`"+ida+"`"+`]; return {Total: (t.first || 0) + t.entries.length, Count: Number(document.querySelector(`+"`"+jump(ida)+" .jbadge`"+`).textContent)}; })()`, &counts)
		count, total := counts.Count, counts.Total
		if count < added || count != total-before {
			t.Fatalf("badge %d, want %d..: %d entries arrived", count, added, total-before)
		}
		if p := readPos(t, tab, la); p.Top != 0 {
			t.Fatalf("the log moved by itself while scrolled up: top %d", p.Top)
		}

		// tap: the bottom, the button and the count gone
		tab.Tap(t, jump(ida))
		tab.Wait(t, `(s) => { const l = document.querySelector(s); return l.scrollTop >= l.scrollHeight - l.clientHeight - 2; }`, la)
		tab.Wait(t, `(s) => document.querySelector(s).hidden`, jump(ida))
		tab.Wait(t, `(s) => document.querySelector(s).hidden`, jump(ida)+" .jbadge")
		tab.WaitText(t, la, pa+" new line 02")

		// each session keeps its own position: a mid-way in a, a different one in b, then back
		mid := readPos(t, tab, la).Max / 2
		scrollTo(ida, mid)
		tab.Wait(t, `(s) => !document.querySelector(s).hidden`, jump(ida))
		if v.Touch {
			tab.Tap(t, "#crumbs .back")
			tab.WaitSel(t, `.card[data-sid="`+idb+`"]`)
		}
		show(idb)
		lb := paneOf(idb) + " .log"
		tab.Wait(t, `(s) => { const l = document.querySelector(s); return l.scrollHeight > l.clientHeight && l.scrollTop >= l.scrollHeight - l.clientHeight - 2; }`, lb)
		quarter := readPos(t, tab, lb).Max / 4
		scrollTo(idb, quarter)
		tab.Wait(t, `(s) => !document.querySelector(s).hidden`, jump(idb))
		if v.Touch {
			tab.Tap(t, "#crumbs .back")
			tab.WaitSel(t, `.card[data-sid="`+ida+`"]`)
		}
		show(ida)
		tab.Wait(t, `(a) => Math.abs(document.querySelector(a[0]).scrollTop - a[1]) <= 2`, []any{la, mid})
		if v.Touch {
			tab.Tap(t, "#crumbs .back")
			tab.WaitSel(t, `.card[data-sid="`+idb+`"]`)
		}
		show(idb)
		tab.Wait(t, `(a) => Math.abs(document.querySelector(a[0]).scrollTop - a[1]) <= 2`, []any{lb, quarter})
	})
}
