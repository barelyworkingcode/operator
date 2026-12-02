package chief

// verb: start chief
// owns: internal/cli/chief/, internal/session/chief.go, internal/session/resume_handover.go, internal/node/resume_handover.go

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestStartChiefOK(t *testing.T) {
	// A scratch node off the mesh is the chief node; op1 already runs the chief on the mesh.
	op2 := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	dir := filepath.Join(op2.Home, fx.Name(t, "chief"))
	t.Cleanup(func() { os.RemoveAll(dir) })
	if r := op2.Op(t, "chief", "set", "--tool", "claude", "--dir", dir); r.Exit != 0 {
		t.Fatalf("chief set: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op2.Op(t, "kill", "chief") })
	// A registered project must not be listed in the prompt, so the absence checks below can fail.
	proj := fx.Name(t, "acme")
	if r := op2.Op(t, "project", "create", proj, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude"); r.Exit != 0 {
		t.Fatalf("project create: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op2.Op(t, "project", "rm", proj) })
	if r := op2.Op(t, "start", "chief"); r.Exit != 0 {
		t.Fatalf("start chief: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	row := op2.WaitState(t, "chief", "idle")
	if row.Role != "operator" && row.Role != "chief" {
		t.Fatalf("row %+v", row)
	}
	// Criterion 1.14: the prompt tells the reader to query for tools and projects, and lists neither.
	// Each answer adds one prompt:yes or prompt:no line to the chief's output, so count them in order.
	checks := []struct {
		needle string
		want   bool
	}{
		{"Finding tools and projects", true},
		{"op tool ls <host>", true},
		{"op tool show <host> <tool>", true},
		{"op project ls", true},
		{"Tools on this node", false},
		{"Projects on this node", false},
		{proj, false},
		{"notice: finished", true},
		{"op peek chief -n 200", true},
		{"op page mockup <slug>", true},
	}
	yes, no := 0, 0
	for _, c := range checks {
		if r := op2.Op(t, "send", "chief", "standin prompt-has "+c.needle); r.Exit != 0 {
			t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		if c.want {
			yes++
		} else {
			no++
		}
		fx.Eventually(t, 15*time.Second, func() bool {
			p := op2.Op(t, "peek", "chief", "-n", "200")
			return p.Exit == 0 && strings.Count(p.Stdout, "prompt:yes") == yes && strings.Count(p.Stdout, "prompt:no") == no
		})
	}
	if r := op2.Op(t, "stop", "chief"); r.Exit != 0 {
		t.Fatalf("stop chief: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op2.WaitState(t, "chief", "exited")
	if r := op2.Op(t, "resume", "chief"); r.Exit != 0 {
		t.Fatalf("resume chief: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op2.WaitState(t, "chief", "idle")
}

// evidence: only the chief node runs the chief.
func TestStartChiefFails(t *testing.T) {
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	op1.WaitState(t, "chief", "idle")
	dir := filepath.Join(op2.Home, fx.Name(t, "chief"))
	t.Cleanup(func() { os.RemoveAll(dir) })
	if r := op2.Op(t, "chief", "set", "--tool", "claude", "--dir", dir); r.Exit != 0 {
		t.Fatalf("chief set: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r := op2.Op(t, "start", "chief")
	if r.Exit != 13 || !strings.Contains(r.Stdout+r.Stderr, op1.Name) {
		t.Fatalf("start chief on a non-chief node: exit %d, want 13 with a hint naming %s: %s%s", r.Exit, op1.Name, r.Stdout, r.Stderr)
	}
	if _, ok := op2.Ps(t, "chief"); ok {
		t.Fatal("a refused start chief left a chief session on op2")
	}
}
