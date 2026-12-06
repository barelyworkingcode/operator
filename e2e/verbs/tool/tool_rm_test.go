package tool

// verb: tool rm
// owns: internal/cli/tool/, internal/session/tools.go

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestToolRmOK(t *testing.T) {
	// Serial: modifies tools on the shared fixture node.
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "trm")
	op1.MustOp(t, "tool", "add", "local", name, "--adapter", "claude", "--path", fx.Bin("claude"))
	op1.MustOp(t, "tool", "rm", "local", name)
	if _, ok := tools(t, op1)[name]; ok {
		t.Fatalf("%s is still in tool ls", name)
	}
	rmNamesSessions(t, op1)
}

// startOn starts a stand-in session on tool and kills it when the test ends.
func startOn(t *testing.T, n *fx.Node, tool string, flags ...string) string {
	t.Helper()
	name := fx.Name(t, "rms")
	args := append([]string{"start", "local", tool, "--dir", t.TempDir(), "--name", name}, flags...)
	n.MustOp(t, args...)
	t.Cleanup(func() { n.Op(t, "kill", name) })
	return name
}

func rmNamesSessions(t *testing.T, op1 *fx.Node) {
	t.Helper()
	for _, asJSON := range []bool{false, true} {
		tool, other := fx.Name(t, "rmt"), fx.Name(t, "rmo")
		for _, n := range []string{tool, other} {
			op1.AddTool(t, "local", n, "--adapter", "claude", "--path", fx.Load(t).Standin)
		}
		running, ended, unrelated := startOn(t, op1, tool), startOn(t, op1, tool), startOn(t, op1, other)
		op1.WaitState(t, running, "idle")
		op1.WaitState(t, ended, "idle")
		op1.MustOp(t, "stop", ended)
		op1.WaitState(t, ended, "exited")
		args := []string{"tool", "rm", "local", tool}
		if asJSON {
			args = append(args, "--json")
		}
		r := op1.MustOp(t, args...)
		if !strings.Contains(r.Stdout, running) || !strings.Contains(r.Stdout, ended) || strings.Contains(r.Stdout, unrelated) {
			t.Fatalf("tool rm %v does not name exactly the tool's sessions (%s, %s; not %s): %s", args, running, ended, unrelated, r.Stdout)
		}
		if asJSON {
			var doc struct {
				Affected []string `json:"affected"`
			}
			r.JSON(t, &doc)
			if len(doc.Affected) != 2 {
				t.Fatalf("tool rm --json affected %v, want the two sessions: %s", doc.Affected, r.Stdout)
			}
		}
	}
}
