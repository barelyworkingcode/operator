// feature: B17
// cli: start, cancel, ps, wait

package pane

import (
	"encoding/json"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

func TestPaneCancel(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.Hold(t, name)

		var d struct {
			Hosts []struct{ Name, Kind string }
		}
		op1.Op(t, "node", "ls", "--json").JSON(t, &d)
		local := ""
		for _, h := range d.Hosts {
			if h.Kind == "local" {
				local = h.Name
			}
		}
		if local == "" {
			t.Fatalf("op node ls lists no local host: %+v", d.Hosts)
		}

		// The page restores its open panes from localStorage at load: set the key, then reload.
		tab := v.Open(t)
		open, _ := json.Marshal([]string{local + "/" + name})
		key, _ := json.Marshal(string(open))
		tab.Eval(t, "(localStorage.setItem('op-page-open', "+string(key)+"), true)", new(bool))
		tab.Reload(t)

		pane := `.pane[data-sid="` + local + "/" + name + `"]`
		if v.Touch {
			// The phone shows one pane at a time: a tap on the session's card zooms to it, and that pane has no data-sid.
			tab.Tap(t, `.card[data-sid="`+local+"/"+name+`"]`)
			pane = ".pane"
		}
		tab.WaitSel(t, pane+` .mark[data-state="busy"]`)
		// The page has no Cancel in the pane menu: it is the action slot, in the head on the phone and in the bar on the tablet.
		cancel := pane + ` [data-act="cancel"]`
		tab.WaitSel(t, cancel)
		tab.Tap(t, cancel)

		if r := op1.Op(t, "wait", name, "--timeout", "20s"); r.Exit != 0 {
			t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		row := op1.WaitState(t, name, "idle")
		if row.Reason != "cancelled" {
			t.Fatalf("ps: reason %q, want cancelled", row.Reason)
		}
		tab.Wait(t, "(s) => !document.querySelector(s)", cancel)
		tab.WaitSel(t, pane+` .mark[data-state="idle"]`)
	})
}
