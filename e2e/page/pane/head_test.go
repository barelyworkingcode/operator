// feature: B16
// cli: start, ps, stats, rename

package pane

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// openPane opens the session's pane on op1's page and returns its selector: a saved open pane is restored from localStorage at load; on the
// phone a tap on the card zooms to the pane, which has no data-sid.
func openPane(t *testing.T, v *page.View, node *fx.Node, name string) (*page.Tab, string) {
	t.Helper()
	return openPaneWith(t, v, node, name, v.Open)
}

// openPaneWith is openPane with the tab opened by open: v.OpenClocked gives a tab whose clock a test moves.
func openPaneWith(t *testing.T, v *page.View, node *fx.Node, name string, open func(*testing.T) *page.Tab) (*page.Tab, string) {
	t.Helper()
	local := localHost(t, node)
	tab := open(t)
	saved, _ := json.Marshal([]string{local + "/" + name})
	key, _ := json.Marshal(string(saved))
	tab.Eval(t, "(localStorage.setItem('op-page-open', "+string(key)+"), true)", new(bool))
	tab.Reload(t)
	pane := `.pane[data-sid="` + local + "/" + name + `"]`
	if v.Touch {
		tab.Tap(t, `.card[data-sid="`+local+"/"+name+`"] .chead`)
		pane = ".pane"
	}
	tab.WaitSel(t, pane+" .mark")
	return tab, pane
}

func localHost(t *testing.T, node *fx.Node) string {
	t.Helper()
	var d struct {
		Hosts []struct{ Name, Kind string }
	}
	node.Op(t, "node", "ls", "--json").JSON(t, &d)
	for _, h := range d.Hosts {
		if h.Kind == "local" {
			return h.Name
		}
	}
	t.Fatalf("op node ls lists no local host: %+v", d.Hosts)
	return ""
}

// paneTitle is the text of the title alone: on the phone the state line sits inside the same element.
func paneTitle(t *testing.T, tab *page.Tab, pane string) string {
	t.Helper()
	var s string
	tab.Eval(t, `document.querySelector('`+pane+` .ptitle').firstChild.textContent`, &s)
	return s
}

type psRow struct {
	Title   string `json:"title"`
	Effort  string `json:"effort"`
	Context *struct {
		Percent float64 `json:"percent"`
	} `json:"context"`
}

func psRowOf(t *testing.T, node *fx.Node, name string) psRow {
	t.Helper()
	var d struct {
		Sessions []struct {
			Name string `json:"name"`
			psRow
		} `json:"sessions"`
	}
	node.Op(t, "ps", "local", "--json").JSON(t, &d)
	for _, s := range d.Sessions {
		if s.Name == name {
			return s.psRow
		}
	}
	t.Fatalf("op ps lists no %s", name)
	return psRow{}
}

// TestPaneHeadState: the head title follows op ps (the name, then the title op rename sets); the indicator is idle, busy while a turn is held,
// and exited after op stop. The popover is the indicator's detail: a tap opens it (a click pins it on the tablet), and the indicator's label
// names the state (the detail lists cache, context, model and tool rows, not the state word).
func TestPaneHeadState(t *testing.T) {
	cfgTool, _ := configTool(t, fx.Load(t).Node(0))
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		// Criterion 8.4: a session with a configuration shows <tool> · <config> in its popover; one without shows the tool alone.
		cname := fx.Name(t, "cw")
		if r := op1.Op(t, "start", "local", cfgTool, "--dir", t.TempDir(), "--name", cname, "--config", "anthropic"); r.Exit != 0 {
			t.Fatalf("start with --config: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		t.Cleanup(func() { op1.Op(t, "kill", cname) })
		op1.WaitState(t, cname, "idle")
		ctab, cpane := openPane(t, v, op1, cname)
		ctab.Tap(t, cpane+" .mark")
		ctab.Wait(t, `([s, want]) => { const d = document.querySelector(s); return d && !d.hidden && d.textContent.includes(want); }`,
			[]any{cpane + " .mark-detail", cfgTool + " · anthropic"})
		ctab.Close()
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		tab, pane := openPane(t, v, op1, name)

		if got, want := paneTitle(t, tab, pane), name; got != want || psRowOf(t, op1, name).Title != "" {
			t.Fatalf("title %q, want the name %q (ps title %q)", got, want, psRowOf(t, op1, name).Title)
		}
		mark := pane + " .mark"
		tab.WaitSel(t, mark+`[data-state="idle"]`)
		label := func(state string) {
			tab.Wait(t, `(s) => document.querySelector(s).getAttribute("aria-label").startsWith("`+state+`.")`, mark)
		}
		label("idle")

		title := "Head " + name
		if r := op1.Op(t, "rename", name, title); r.Exit != 0 {
			t.Fatalf("rename: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		if got := psRowOf(t, op1, name).Title; got != title {
			t.Fatalf("ps title %q, want %q", got, title)
		}
		tab.Wait(t, `(s) => document.querySelector(s).firstChild.textContent === `+fmt.Sprintf("%q", title), pane+" .ptitle")

		op1.Hold(t, name)
		tab.WaitSel(t, mark+`[data-state="busy"]`)
		label("busy")

		// the popover opens on a tap and is gone again on the next
		detail := pane + " .mark-detail"
		tab.Tap(t, mark)
		tab.Wait(t, `(s) => { const d = document.querySelector(s); return d && !d.hidden && d.textContent.includes("Model"); }`, detail)
		tab.Tap(t, mark)
		tab.Wait(t, `(s) => document.querySelector(s).hidden`, detail)

		// the phone shows the state word under the title
		if v.Touch {
			tab.Wait(t, `(s) => /^busy/.test(document.querySelector(s).textContent)`, pane+" .ptitle .pstate")
		}

		if r := op1.Op(t, "stop", name); r.Exit != 0 {
			t.Fatalf("stop: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		op1.WaitState(t, name, "exited")
		tab.WaitSel(t, mark+`[data-state="exited"]`)
		label("exited")
		if got := paneTitle(t, tab, pane); got != title {
			t.Fatalf("title after stop %q, want %q", got, title)
		}
	})
}

// TestPaneHeadContext: a session with no turn shows the empty ring and the effort it launched with; after a turn the stand-in reports
// (standin ctx) the ring's data-pct equals the percent op ps gives, and the model row of the popover carries the effort of op ps.
func TestPaneHeadContext(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t, fx.Flags("--effort", "high"))
		op1.WaitState(t, name, "idle")
		if e := psRowOf(t, op1, name).Effort; e != "high" {
			t.Fatalf("ps effort %q, want high", e)
		}
		tab, pane := openPane(t, v, op1, name)
		mark := pane + " .mark"

		// no turn yet: the empty ring, with no percentage
		tab.WaitSel(t, mark+`[data-ctx="empty"]`)
		if n := tab.Count(t, mark+"[data-pct]"); n != 0 {
			t.Fatal("the ring has a percentage before any turn")
		}

		if r := op1.Op(t, "send", name, "standin ctx 50000 25000 0 200000"); r.Exit != 0 {
			t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		fx.Eventually(t, 30e9, func() bool { r := psRowOf(t, op1, name); return r.Context != nil && r.Context.Percent > 0 })
		op1.WaitState(t, name, "idle")
		want := psRowOf(t, op1, name)
		if want.Context.Percent != 37.5 {
			t.Fatalf("ps context percent %v, want 37.5 (75000 of 200000)", want.Context.Percent)
		}

		tab.WaitSel(t, mark+`[data-ctx="ring"]`)
		var pct float64
		tab.Wait(t, `(s) => +document.querySelector(s).dataset.pct === 37.5`, mark)
		tab.Eval(t, `+document.querySelector('`+mark+`').dataset.pct`, &pct)
		if pct != want.Context.Percent {
			t.Fatalf("ring data-pct %v, ps context percent %v", pct, want.Context.Percent)
		}

		// the popover shows the percentage (rounded) and the model with the effort
		tab.Tap(t, mark)
		ctx := pane + " .mark-detail .mark-ctx"
		tab.Wait(t, `(s) => document.querySelector(s).textContent.includes("Context 38% used")`, ctx)
		var model string
		tab.Eval(t, `[...document.querySelectorAll('`+pane+` .mark-detail .mrow')].find(r => r.firstChild.textContent === "Model").lastChild.textContent`, &model)
		if !strings.HasSuffix(model, " · "+want.Effort) {
			t.Fatalf("popover model row %q, want it to end with the ps effort %q", model, want.Effort)
		}
	})
}

// until repeats step until done is true: the page drops an action that lands while a load is in flight and does not repeat it, so a
// user repeats it. Each attempt gets 3 s to show its effect; the test fails naming what it waited for after d.
func until(t *testing.T, what string, d time.Duration, step func(), done func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		step()
		try := time.Now().Add(3 * time.Second)
		for time.Now().Before(try) {
			if done() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	t.Fatalf("not true after %s: %s", d, what)
}
