// feature: B10
// cli: start, wait, ps

package ops

import (
	"sync"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// Clear ended clears every ended terminal session on every node, so one view's click would take the other
// view's quick sessions before it looked at them. page.Views runs its two subtests in parallel; a lock runs
// them one at a time.
var one sync.Mutex

func terminal(t *testing.T, op1 *fx.Node, tool, script, prefix string) string {
	t.Helper()
	name := fx.Name(t, prefix)
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name); r.Exit != 0 {
		t.Fatalf("start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	return name
}

func TestClearEnded(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		one.Lock()
		defer one.Unlock()
		op1 := fx.Load(t).Node(0)
		quick, long := "clear-ended-quick-"+v.Name, "clear-ended-long-"+v.Name
		for tool, script := range map[string]string{quick: "exit 0", long: "sleep 600"} {
			if r := op1.Op(t, "tool", "add", "local", tool, "--adapter", "terminal", "--path", "/bin/sh", "--arg", "-c", "--arg", script); r.Exit != 0 {
				t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
		}
		a := terminal(t, op1, quick, "", "ce")
		b := terminal(t, op1, quick, "", "ce")
		live := terminal(t, op1, long, "", "cl")
		op1.WaitState(t, a, "exited")
		op1.WaitState(t, b, "exited")
		op1.WaitState(t, live, "running")

		var d struct{ Hosts []struct{ Name, Kind string } }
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
		row := func(n string) string { return `[data-sid="` + local + "/" + n + `"]` }

		tab := v.Open(t)
		tab.WaitSel(t, `.nodes .treeclosed[data-ready="1"]`)
		tab.Tap(t, `.nodes .treeclosed .tcaret`)
		tab.WaitSel(t, `.nodes [data-group="closed:ended"]`)
		tab.Tap(t, `.nodes [data-group="closed:ended"] .tcaret`)
		// The page counts every node's ended sessions, so the count is not asserted: the test waits for its own
		// rows to show as ended, and for its own rows to go.
		tab.WaitSel(t, row(a)+` .light.exited`)
		tab.WaitSel(t, row(b)+` .light.exited`)
		tab.WaitSel(t, row(live)+` .light.running`)
		btn := `[data-act="clear-ended"]`
		tab.WaitSel(t, btn)
		tab.Tap(t, btn)

		for _, n := range []string{a, b} {
			fx.Eventually(t, 30e9, func() bool {
				_, ok := op1.Ps(t, n)
				return !ok
			})
			tab.Wait(t, "(s) => !document.querySelector(s)", row(n))
		}
		if r, ok := op1.Ps(t, live); !ok || r.State != "running" {
			t.Fatalf("live session after Clear ended: %+v listed %v", r, ok)
		}
		tab.WaitSel(t, row(live))
	})
}
