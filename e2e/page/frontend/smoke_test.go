// feature: smoke
// cli: node ls

package frontend

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

func TestPageLoads(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		var d struct {
			Hosts []struct{ Name, Kind string }
		}
		fx.Load(t).Node(0).Op(t, "node", "ls", "--json").JSON(t, &d)
		local := ""
		for _, h := range d.Hosts {
			if h.Kind == "local" {
				local = h.Name // the page names op1 by its host name in op node ls, not by its mesh name
			}
		}
		if local == "" {
			t.Fatalf("op node ls lists no local host: %+v", d.Hosts)
		}
		tab := v.Open(t)
		tab.WaitText(t, ".nodes", local)
		if tab.Title(t) == "" {
			t.Fatal("the document title is empty")
		}
		if errs := tab.ConsoleErrors(t); len(errs) > 0 {
			t.Fatalf("console errors: %v", errs)
		}
	})
}
