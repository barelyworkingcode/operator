// feature: B29
// cli: goal add, goal done, goal rm

package ops

import (
	"sync"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// Goals live on op1's chief node, so phone and tablet views run one at a time.
var goalsMu sync.Mutex

func TestGoalsView(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		goalsMu.Lock()
		defer goalsMu.Unlock()
		op1 := fx.Load(t).Node(0)
		mustOp := func(args ...string) fx.Result {
			r := op1.Op(t, args...)
			if r.Exit != 0 {
				t.Fatalf("op %v: exit %d: %s%s", args, r.Exit, r.Stdout, r.Stderr)
			}
			return r
		}
		addGoal := func(text string) string {
			var res struct{ Goal struct{ ID string } }
			mustOp("goal", "add", text, "--json").JSON(t, &res)
			t.Cleanup(func() { op1.Op(t, "goal", "rm", res.Goal.ID) })
			return res.Goal.ID
		}
		tab := v.OpenClocked(t)
		tab.Tap(t, `.treesw [data-mode="goals"]`)
		tab.WaitSel(t, `.nodes[data-tree="goals"][data-gready="1"]`)
		tab.WaitText(t, `.nodes .empty-note`, "No active goals")
		tab.WaitGone(t, `.treesw [data-mode="goals"] .gcount`)
		tab.Wait(t, `(_) => { const b = document.querySelector('.treesw [data-act="tree-topic-new"]'); return !b || b.hidden; }`, true)

		g1Text, g2Text := "Ship the release", "Verify the full release checklist across every node without truncating this long wrapped goal"
		g1, g2 := addGoal(g1Text), addGoal(g2Text)
		tab.Clock(t, 10*time.Second)
		tab.WaitText(t, `.treesw [data-mode="goals"] .gcount`, "2")
		tab.WaitSel(t, `.nodes .grow[data-goal="`+g2+`"]`)
		var rows []struct{ ID, GID, Text, Age string }
		tab.Eval(t, `[...document.querySelectorAll(".nodes .grow")].map(r => ({ID: r.dataset.goal, GID: r.querySelector(".gid")?.textContent.trim() || "", Text: r.querySelector(".gtext")?.textContent.trim() || "", Age: r.querySelector(".gage")?.textContent.trim() || ""}))`, &rows)
		if len(rows) != 2 || rows[0].ID != g1 || rows[0].GID != g1 || rows[0].Text != g1Text || rows[0].Age == "" || rows[1].ID != g2 || rows[1].GID != g2 || rows[1].Text != g2Text || rows[1].Age == "" {
			t.Fatalf("goal rows: %+v", rows)
		}
		tab.WaitGone(t, `.nodes .grow button, .nodes .grow input, .nodes .grow form`)

		tab.Reload(t)
		tab.WaitSel(t, `.treesw [data-mode="goals"][aria-pressed="true"]`)
		tab.WaitSel(t, `.nodes[data-tree="goals"][data-gready="1"] .grow[data-goal="`+g2+`"]`)
		tab.Tap(t, `.treesw [data-mode="topic"]`)
		tab.WaitSel(t, `.nodes[data-tree="topic"]`)
		tab.WaitGone(t, `.nodes .grow`)
		tab.WaitGone(t, `.nodes[data-gready]`)
		tab.WaitText(t, `.treesw [data-mode="goals"] .gcount`, "2")
		mustOp("goal", "done", g1)
		mustOp("goal", "done", g2)
		tab.Tap(t, `.treesw [data-mode="goals"]`)
		tab.WaitText(t, `.nodes .empty-note`, "No active goals")
		tab.WaitGone(t, `.treesw [data-mode="goals"] .gcount`)
	})
}
