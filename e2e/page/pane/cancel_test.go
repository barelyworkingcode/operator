// feature: B17
// cli: start, cancel, ps, wait

package pane

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

func TestPaneCancel(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.Hold(t, name)
		if !op1.MustPsRow(t, name).CanCancel {
			t.Fatalf("ps: claude can_cancel false, want true")
		}

		tool, agy := fx.Name(t, "agy"), fx.Name(t, "agyc")
		op1.AddTool(t, "local", tool, "--adapter", "agy", "--path", fx.Load(t).Standin)
		op1.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", agy)
		t.Cleanup(func() { op1.Op(t, "kill", agy) })
		op1.WaitState(t, agy, "idle")
		atab, apane := v.OpenPane(t, op1, agy)
		op1.Hold(t, agy)
		if op1.MustPsRow(t, agy).CanCancel {
			t.Fatalf("ps: agy can_cancel true, want false")
		}
		atab.WaitSel(t, apane+` .mark[data-state="busy"]`)
		if n := atab.Count(t, apane+` [data-act="cancel"]`); n != 0 {
			t.Fatalf("agy pane shows %d Cancel buttons, want 0", n)
		}
		atab.Close()

		tab, pane := v.OpenPane(t, op1, name)
		tab.WaitSel(t, pane+` .mark[data-state="busy"]`)
		// The page has no Cancel in the pane menu: it is the action slot, in the head on the phone and in the bar on the tablet.
		cancel := pane + ` [data-act="cancel"]`
		tab.WaitSel(t, cancel)
		tab.Tap(t, cancel)

		op1.MustOp(t, "wait", name, "--timeout", "20s")
		row := op1.WaitState(t, name, "idle")
		if row.Reason != "cancelled" {
			t.Fatalf("ps: reason %q, want cancelled", row.Reason)
		}
		tab.Wait(t, "(s) => !document.querySelector(s)", cancel)
		tab.WaitSel(t, pane+` .mark[data-state="idle"]`)
	})
}
