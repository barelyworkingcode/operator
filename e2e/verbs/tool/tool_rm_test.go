package tool

// verb: tool rm
// owns: internal/cli/tool/, internal/session/tools.go

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestToolRmOK(t *testing.T) {
	// Serial: the store is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "trm")
	if r := op1.Op(t, "tool", "add", "local", name, "--adapter", "claude", "--path", fx.Bin("claude")); r.Exit != 0 {
		t.Fatalf("add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "tool", "rm", "local", name); r.Exit != 0 {
		t.Fatalf("rm: exit %d: %s", r.Exit, r.Stderr)
	}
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
	if r := n.Op(t, args...); r.Exit != 0 {
		t.Fatalf("start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "kill", name) })
	return name
}

func rmNamesSessions(t *testing.T, op1 *fx.Node) {
	t.Helper()
	for _, asJSON := range []bool{false, true} {
		tool, other := fx.Name(t, "rmt"), fx.Name(t, "rmo")
		for _, n := range []string{tool, other} {
			if r := op1.Op(t, "tool", "add", "local", n, "--adapter", "claude", "--path", fx.Load(t).Standin); r.Exit != 0 {
				t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
			t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", n) })
		}
		running, ended, unrelated := startOn(t, op1, tool), startOn(t, op1, tool), startOn(t, op1, other)
		op1.WaitState(t, running, "idle")
		op1.WaitState(t, ended, "idle")
		if r := op1.Op(t, "stop", ended); r.Exit != 0 {
			t.Fatalf("stop: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		op1.WaitState(t, ended, "exited")
		args := []string{"tool", "rm", "local", tool}
		if asJSON {
			args = append(args, "--json")
		}
		r := op1.Op(t, args...)
		if r.Exit != 0 {
			t.Fatalf("tool rm %v: exit %d: %s%s", args, r.Exit, r.Stdout, r.Stderr)
		}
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
