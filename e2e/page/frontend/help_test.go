// feature: C07
// cli: start

package frontend

import (
	"reflect"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// helpJS reads the Help panel: each tab's id, whether it is the selected one, whether its body is hidden, and how many rows the body holds;
// the step-key labels shown with their data-help-key.
const helpJS = `(() => {
  const p = document.getElementById("helpPanel");
  const tabs = [...p.querySelectorAll('[role=tab]')].map((b) => {
    const body = p.querySelector('[role=tabpanel][data-tab="' + b.dataset.tab + '"]');
    return {Id: b.dataset.tab, Selected: b.getAttribute("aria-selected") === "true", Hidden: body.hidden, Rows: body.querySelectorAll(".hrow").length};
  });
  const keys = {};
  p.querySelectorAll("[data-help-key]").forEach((k) => { keys[k.dataset.helpKey] = k.textContent; });
  return {Tabs: tabs, Keys: keys};
})()`

type helpState struct {
	Tabs []struct {
		Id               string
		Selected, Hidden bool
		Rows             int
	}
	Keys map[string]string
}

func readHelp(t *testing.T, tab *page.Tab) helpState {
	t.Helper()
	var s helpState
	tab.Eval(t, helpJS, &s)
	return s
}

// TestHelpTabs: the Help panel opens on its first tab; choosing a tab shows that tab's rows and hides the others; the Keys tab lists
// the page's default step keys (Ctrl+, Ctrl+. Ctrl+/); closing the panel returns focus to the gear, whose drawer holds Help.
func TestHelpTabs(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		fx.Load(t).Node(0)
		tab := v.Open(t)
		tab.Tap(t, `#gearBtn`)
		tab.Tap(t, `#settingsPanel #helpRow`)
		tab.WaitSel(t, `#helpPanel[data-state="open"] [role=tab]`)

		s := readHelp(t, tab)
		if len(s.Tabs) < 2 {
			t.Fatalf("Help has %d tabs, want several", len(s.Tabs))
		}
		if !s.Tabs[0].Selected {
			t.Fatalf("Help opens on %q, want its first tab %q", selected(s), s.Tabs[0].Id)
		}
		want := map[string]string{"prev": "Ctrl+,", "next": "Ctrl+.", "up": "Ctrl+/"}
		if !reflect.DeepEqual(s.Keys, want) {
			t.Fatalf("the Keys tab lists %v, want the default step keys %v", s.Keys, want)
		}

		for i := range s.Tabs {
			id := s.Tabs[i].Id
			tab.Tap(t, `#helpPanel [role=tab][data-tab="`+id+`"]`)
			tab.WaitSel(t, `#helpPanel [role=tab][data-tab="`+id+`"][aria-selected="true"]`)
			got := readHelp(t, tab)
			for _, x := range got.Tabs {
				if x.Selected != (x.Id == id) || x.Hidden == (x.Id == id) {
					t.Fatalf("after choosing %q: tab %q selected=%v body hidden=%v", id, x.Id, x.Selected, x.Hidden)
				}
				if x.Id == id && x.Rows == 0 {
					t.Fatalf("tab %q shows no rows", id)
				}
			}
		}

		tab.Press(t, "", "Escape")
		tab.Wait(t, `(_) => !document.getElementById("helpPanel")`, true)
		if f := readFocus(t, tab); f != "gearBtn" {
			t.Fatalf("after closing Help focus is on %q, want gearBtn", f)
		}
	})
}

func selected(s helpState) string {
	for _, x := range s.Tabs {
		if x.Selected {
			return x.Id
		}
	}
	return ""
}

func readFocus(t *testing.T, tab *page.Tab) string {
	t.Helper()
	var f string
	tab.Eval(t, `document.activeElement ? document.activeElement.id : ""`, &f)
	return f
}
