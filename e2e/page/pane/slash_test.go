// feature: B20
// cli: slash, peek

package pane

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestSlashHint: typing / lists the Claude tool's commands in the order op slash --list gives them, without op's own; picking one fills
// the box; an unlisted line typed with Enter reaches the session exactly as typed.
func TestSlashHint(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")

		var list struct {
			Commands []struct{ Name, Source string }
		}
		op1.MustOpJSON(t, &list, "slash", name, "--list", "--json")
		var want []string
		for _, c := range list.Commands {
			if c.Source != "op" {
				want = append(want, c.Name)
			}
		}
		if len(want) == 0 {
			t.Fatalf("op slash --list: %+v", list.Commands)
		}

		tab, pane := v.OpenPane(t, op1, name)
		box := pane + ` textarea[name="message"]`
		tab.WaitSel(t, box+":not([disabled])")
		hint := pane + " #slashhint"
		rows := hint + " button[data-slash]"
		// the page reads the command list once and shows no row when that call fails, until the next keystroke: type again
		until(t, "the command rows under the box after typing /", 30*time.Second,
			func() { tab.Fill(t, box, "/") }, func() bool { return tab.Count(t, rows) > 0 })
		var got []string
		tab.Eval(t, `[...document.querySelectorAll(`+page.JS(hint+" button[data-slash]")+`)].map(b => b.dataset.slash)`, &got)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("hint rows %v, want %v (the tool's rows, as op slash --list)", got, want)
		}

		// pick /effort: it takes an argument, so the box fills with "/effort " and the user adds one
		effort := hint + ` button[data-slash="effort"]`
		until(t, `the box holding "/effort " after a tap on its row`, 30*time.Second, func() {
			if tab.Count(t, effort) > 0 {
				tab.Tap(t, effort)
			}
		}, func() bool {
			var v string
			tab.Eval(t, `document.querySelector(`+page.JS(box)+`).value`, &v)
			return v == "/effort "
		})
		line := "/fixture-skill  two words  "
		tab.Fill(t, box, line)
		tab.Press(t, box, "Enter")

		fx.Eventually(t, 30e9, func() bool {
			var doc struct {
				Reply string `json:"reply"`
			}
			r := op1.Op(t, "wait", name, "--json", "--timeout", "5s")
			return r.Exit == 0 && json.Unmarshal([]byte(r.Stdout), &doc) == nil && strings.Contains(doc.Reply, strconv.Quote(line))
		})
		tab.Wait(t, "(s) => !document.querySelector(s)", hint)
	})
}
