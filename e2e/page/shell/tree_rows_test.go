// feature: B09
// cli: node ls, ps, start

package shell

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// firstRows is the first session row under node name in the Nodes list: the list is flat, a node row then that node's session rows,
// and a session row other than the chief's sits in a swipe wrapper, so the row is found inside either.
const firstRows = `(name) => {
	const nodes = [...document.querySelectorAll(".nodes > *")];
	const i = nodes.findIndex(r => r.classList.contains("nrow") && r.querySelector(".nn").textContent === name);
	const next = nodes[i + 1];
	const row = !next ? null : next.classList.contains("srow") ? next : next.querySelector(".srow");
	return row ? row.querySelector(".st").textContent : "";
}`

// lightOf is what the row's light shows for a state op ps reports: the page draws an ended session with the exited light.
func lightOf(state string) string {
	if state == "dead" || state == "stopped" || state == "exited" {
		return "exited"
	}
	return state
}

// rowLight reads the light class of the row of one session.
const rowLight = `(sess) => { const r = document.querySelector('.nodes .srow[data-sid$="/' + sess + '"] .light'); return r ? [...r.classList].find(c => c !== "light") : ""; }`

// TestTreeRows: by node, the chief row comes first under op1, a session's row shows the state op ps reports, and stopping it from the CLI
// changes the row without a reload.
func TestTreeRows(t *testing.T) {
	f := fx.Load(t)
	op1 := f.Node(0)
	agyTool := fx.Name(t, "agy")
	if r := op1.Op(t, "tool", "add", "local", agyTool, "--adapter", "agy", "--path", f.Standin); r.Exit != 0 {
		t.Fatalf("tool add %s: exit %d: %s%s", agyTool, r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", agyTool) })

	page.Views(t, func(t *testing.T, v *page.View) {
		a, b := op1.Session(t, fx.Message("hi")), op1.Session(t, fx.Message("hi"))
		stateA := op1.WaitState(t, a, "idle").State
		stateB := op1.WaitState(t, b, "idle").State
		agySess := fx.Name(t, "agys")
		if r := op1.Op(t, "start", "local", agyTool, "--dir", t.TempDir(), "--name", agySess, "--", "hi"); r.Exit != 0 {
			t.Fatalf("start %s: exit %d: %s%s", agySess, r.Exit, r.Stdout, r.Stderr)
		}
		t.Cleanup(func() { op1.Op(t, "kill", agySess) })

		tab := v.Open(t)
		tab.Tap(t, `.treesw [data-mode="node"]`)
		tab.WaitSel(t, `.nodes .nrow`)
		tab.Wait(t, `(name) => (`+firstRows+`)(name) === "Chief of staff"`, "local")
		for _, s := range [][2]string{{a, stateA}, {b, stateB}} {
			tab.Wait(t, `([sess, want]) => (`+rowLight+`)(sess) === want`, []any{s[0], lightOf(s[1])})
		}
		tab.Wait(t, `(sess) => {
			const mdl = document.querySelector('.nodes .srow[data-sid$="/' + sess + '"] .sdet .model');
			return mdl && mdl.textContent === "standin-agy-model";
		}`, agySess)
		if n := tab.Count(t, `.nodes .srow[data-sid$="/`+agySess+`"] .sdet .eff`); n != 0 {
			t.Fatalf("default agy row has %d .eff elements, want 0", n)
		}
		if det := tab.Text(t, `.nodes .srow[data-sid$="/`+agySess+`"] .sdet`); strings.Contains(strings.ToLower(det), "unknown") {
			t.Fatalf("default agy row .sdet = %q, must not contain unknown", det)
		}

		if r := op1.Op(t, "stop", a); r.Exit != 0 {
			t.Fatalf("stop %s: exit %d: %s%s", a, r.Exit, r.Stdout, r.Stderr)
		}
		stopped := op1.WaitState(t, a, "exited").State
		tab.Wait(t, `(sess) => {
            const head = document.querySelector('.nodes [data-group="node-completed"]');
            return head && Number(head.querySelector('.tcount').textContent) > 0 &&
                head.querySelector('[aria-expanded="false"]') &&
                !document.querySelector('.nodes .srow[data-sid$="/' + sess + '"]');
        }`, a)
		tab.Tap(t, `.nodes [data-group="node-completed"] .tcaret`)
		tab.Wait(t, `([sess, want]) => (`+rowLight+`)(sess) === want`, []any{a, lightOf(stopped)})
		tab.Wait(t, `([ended, live]) => {
            const rows = [...document.querySelector('.nodes').children];
            const head = rows.findIndex(r => r.dataset.group === "node-completed");
            const index = sess => rows.findIndex(r => r.matches('.srow[data-sid$="/' + sess + '"]') || r.querySelector('.srow[data-sid$="/' + sess + '"]'));
            return index(live) >= 0 && index(live) < head && index(ended) > head;
        }`, []any{a, b})
		tab.Tap(t, `.nodes [data-group="node-completed"] .tcaret`)
		tab.Wait(t, `(sess) => !document.querySelector('.nodes .srow[data-sid$="/' + sess + '"]')`, a)
		if got, _ := op1.Ps(t, b); lightOf(got.State) != lightOf(stateB) {
			t.Fatalf("%s changed state to %s when %s stopped", b, got.State, a)
		}

		if r := op1.Op(t, "stop", b); r.Exit != 0 {
			t.Fatalf("stop %s: exit %d: %s%s", b, r.Exit, r.Stdout, r.Stderr)
		}
		op1.WaitState(t, b, "exited")
		tab.Tap(t, `.nodes [data-group="node-completed"] .tcaret`)
		tab.Wait(t, `([x, y]) => {
            const rows = [...document.querySelector('.nodes').children];
            const head = rows.findIndex(r => r.dataset.group === "node-completed");
            const under = rows.slice(head + 1);
            const has = sess => under.some(r => r.matches('.srow[data-sid$="/' + sess + '"]') || r.querySelector('.srow[data-sid$="/' + sess + '"]'));
            const ages = under.flatMap(r => [...r.querySelectorAll(".sage[data-aat]")].map(e => Number(e.dataset.aat)));
            return head >= 0 && has(x) && has(y) && ages.length >= 2 && ages.every((v, i) => i === 0 || v <= ages[i - 1]);
        }`, []any{a, b})
	})
}
