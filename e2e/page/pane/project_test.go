// feature: B25
// cli: project create, project set, project ls, ps

package pane

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// openPickerOn opens the page at the view and the new session form of the node: on the phone through + New and the node button,
// on the tablet through the + on the node's row in By node.
func openPickerOn(t *testing.T, v *page.View, node string) (*page.Tab, string) {
	t.Helper()
	tab := v.Open(t)
	tab.Tap(t, `.treesw [data-mode="node"]`)
	tab.WaitSel(t, `.nodes .nrow`)
	if v.Touch {
		pickNode(t, tab, node)
	} else {
		tab.Tap(t, `.nodes .nrow .newsess[aria-label="New session on `+node+`"]`)
	}
	form := `form.pick[data-node="` + node + `"]`
	tab.WaitSel(t, form+`[data-state="ready"]`)
	return tab, form
}

// TestNewProject: New project… with a name, a folder and the stand-in tool saves; op project ls lists it with those fields.
func TestNewProject(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name, dir := fx.Name(t, "np"), t.TempDir()
		tab, form := openStart(t, v)

		tab.Tap(t, form+` button[data-newproject]`)
		tab.Fill(t, form+` input[name="pname"]`, name)
		tab.Fill(t, form+` input[name="pdir"]`, dir)
		tab.Tap(t, form+` button.ptool[data-tool="claude"]`)
		tab.Tap(t, form+` button[type="submit"]`)
		t.Cleanup(func() { op1.Op(t, "project", "rm", name) })

		// the saved project becomes the selected card
		card := form + ` button.proj[data-project="` + name + `"]`
		tab.WaitSel(t, card)
		tab.Wait(t, `(s) => document.querySelector(s).getAttribute("aria-pressed") === "true"`, card)

		want, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		var ls struct {
			Projects []struct{ Name, Dir, Tool string }
		}
		fx.Eventually(t, 30*time.Second, func() bool {
			op1.MustOpJSON(t, &ls, "project", "ls", "--json")
			for _, p := range ls.Projects {
				if p.Name == name {
					if p.Tool != "claude" || (p.Dir != dir && p.Dir != want) {
						t.Fatalf("project ls has %s at %s with %s, want %s with claude", name, p.Dir, p.Tool, dir)
					}
					return true
				}
			}
			return false
		})

		// the setting made on the CLI shows as a badge on this card when the popup opens again
		op1.MustOp(t, "project", "set", name, "--workers", "container")
		tab.Close()
		tab, form = openStart(t, v)
		tab.WaitSel(t, form+` button.proj[data-project="`+name+`"] .pworkers`)
		var badge string
		tab.Eval(t, `document.querySelector('`+form+` button.proj[data-project="`+name+`"] .pworkers').textContent`, &badge)
		if strings.TrimSpace(badge) != "container" {
			t.Fatalf("card of %s shows workers badge %q, want container", name, badge)
		}

		// a vm project shows the chip vm
		op1.MustOp(t, "project", "set", name, "--workers", "vm")
		tab.Close()
		tab, form = openStart(t, v)
		tab.WaitSel(t, form+` button.proj[data-project="`+name+`"] .pworkers`)
		tab.Eval(t, `document.querySelector('`+form+` button.proj[data-project="`+name+`"] .pworkers').textContent`, &badge)
		if strings.TrimSpace(badge) != "vm" {
			t.Fatalf("card of %s shows workers badge %q, want vm", name, badge)
		}
	})
}

// pickNode waits for the node's row to take new sessions, opens the new session form with + New and, for a node other than local,
// taps that node's button in it.
func pickNode(t *testing.T, tab *page.Tab, node string) {
	t.Helper()
	tab.WaitSel(t, `.nodes .nrow .newsess[aria-label="New session on `+node+`"]:enabled`)
	tab.Tap(t, `[data-act="new-session"]`)
	if node != "local" {
		tab.Tap(t, `form.pick button.pnode[data-node="`+node+`"]`)
	}
}
