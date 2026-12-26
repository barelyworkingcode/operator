// feature: C16
// cli: node ls, start, topic new

package shell

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestMeshMap: Mesh opens on Graph: a node per mesh node with this one at the hub, an orb per live session, a topic pill that lights
// the topic, and a tapped node fills the inspector with the node and its open topics. Grid keeps the selection on its tiles and chips;
// a tapped orb opens its pane. On the tablet, Ctrl+K opens Quick Jump: a node name selects its node, a session name goes to its pane.
func TestMeshMap(t *testing.T) {
	// The topic and the op2 worker are node-wide, so the views run one after the other.
	for _, v := range page.AllViews() {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			f := fx.Load(t)
			op1, op2, op3 := f.Node(0), f.Node(1), f.Node(2)
			host := page.LocalHost(t, op1)
			worker := fx.Name(t, "mw")
			op1.MustOp(t, "start", op2.Name, "claude", "--dir", t.TempDir(), "--name", worker)
			t.Cleanup(func() { op2.Op(t, "kill", worker) })
			title := fx.Name(t, "topic")
			topic := op1.NewTopic(t, title)

			tab := v.Open(t)
			tab.Tap(t, `#modes [data-mode="mesh"]`)
			tab.WaitSel(t, `#modes [data-mode="mesh"][aria-pressed="true"]`)
			node := func(n string) string { return `.mgnode[data-node="` + n + `"]` }
			orb := `.mgorb[data-sid="` + op2.Name + "/" + worker + `"]`
			tab.WaitSel(t, `.mview [data-mview="graph"][aria-pressed="true"]`)
			tab.WaitSel(t, node(host)+"[data-hub]")
			tab.WaitSel(t, node(op2.Name))
			tab.WaitSel(t, node(op3.Name)+`:not([data-state="offline"])`)
			tab.Wait(t, `(a) => { const e = document.querySelector(a[0]); return !!e && e.querySelector("title").textContent.includes(a[1]); }`, []string{orb + `[data-role="worker"]`, worker})
			tab.Tap(t, `.mgtopic[data-topic="`+topic+`"]`)
			tab.WaitSel(t, `.mgtopic[data-topic="`+topic+`"][aria-pressed="true"]`)
			tab.WaitSel(t, `#meshGraph[data-hot="`+topic+`"]`)
			tab.Tap(t, node(host))
			tab.WaitSel(t, node(host)+`[aria-selected="true"]`)
			topicRow := `#meshInspector .mtopic[data-topic="` + topic + `"]`
			tab.Wait(t, `(a) => { const e = document.querySelector(a[0]); return !!e && e.textContent.includes(a[1]) && e.textContent.includes("idle"); }`, []string{topicRow, title})
			var ins struct{ Text, Topic string }
			tab.Eval(t, `({Text: document.getElementById("meshInspector").textContent, Topic: document.querySelector('#meshInspector .mtopic[data-topic="`+topic+`"]').textContent})`, &ins)
			for _, want := range []string{host, "local", "online"} {
				if !strings.Contains(ins.Text, want) {
					t.Fatalf("inspector %q lacks %q", ins.Text, want)
				}
			}
			if !strings.Contains(ins.Topic, title) || !strings.Contains(ins.Topic, "idle") {
				t.Fatalf("topic row %q lacks the title %q and idle", ins.Topic, title)
			}

			tab.Tap(t, `[data-mview="grid"]`)
			tile := func(n string) string { return `.mtile[data-node="` + n + `"]` }
			for _, n := range []string{host, op2.Name, op3.Name} {
				tab.WaitSel(t, tile(n)+" .light.idle")
			}
			tab.WaitSel(t, tile(op2.Name)+` .mchip[data-sid="`+op2.Name+"/"+worker+`"]`)
			tab.WaitSel(t, tile(host)+`[aria-selected="true"]`)

			tab.Tap(t, `[data-mview="graph"]`)
			tab.Tap(t, orb)
			tab.WaitSel(t, `#modes [data-mode="workspace"][aria-pressed="true"]`)
			tab.Wait(t, visibleJS, `#ws .pane[data-id="p:`+op2.Name+"/"+worker+`"]`)

			// Quick Jump is a keyboard chord: the phone has no keyboard
			if !v.IsTablet() {
				return
			}
			tab.Press(t, "body", "Control+K")
			tab.WaitSel(t, `#quickJump[open] input:focus`)
			tab.Fill(t, `#quickJump input`, op2.Name)
			tab.Press(t, `#quickJump input`, "Enter")
			tab.WaitSel(t, `#modes [data-mode="mesh"][aria-pressed="true"]`)
			tab.WaitSel(t, node(op2.Name)+`[aria-selected="true"]`)

			tab.Press(t, "body", "Control+K")
			tab.WaitSel(t, `#quickJump[open] input:focus`)
			tab.Fill(t, `#quickJump input`, worker)
			tab.Press(t, `#quickJump input`, "Enter")
			tab.WaitSel(t, `#modes [data-mode="workspace"][aria-pressed="true"]`)
			tab.Wait(t, visibleJS, `#ws .pane[data-id="p:`+op2.Name+"/"+worker+`"]`)
		})
	}
}
