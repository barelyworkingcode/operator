// Package wait holds the verb tests of internal/cli/wait.
package wait

// verb: wait
// owns: internal/cli/wait/, internal/session/wait.go, internal/session/stall.go, internal/session/busy.go

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestWaitOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	if r := op1.Op(t, "send", name, "hello"); r.Exit != 0 {
		t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	// The node's own name reaches the same session as the bare name.
	if r := op1.Op(t, "wait", op1.Name+"/"+name, "--timeout", "30s"); r.Exit != 0 {
		t.Fatalf("wait %s/%s: exit %d: %s%s", op1.Name, name, r.Exit, r.Stdout, r.Stderr)
	}
	// A bare name held only on another node is found on the mesh.
	op2 := fx.Load(t).Node(1)
	remote := op2.Session(t)
	if r := op1.Op(t, "wait", remote, "--timeout", "30s"); r.Exit != 0 {
		t.Fatalf("wait %s held on %s: exit %d: %s%s", remote, op2.Name, r.Exit, r.Stdout, r.Stderr)
	}
	// A bare number is seconds.
	if r := op1.Op(t, "wait", name, "--timeout", "30"); r.Exit != 0 {
		t.Fatalf("wait --timeout 30: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

// TestWaitNeedsYou: a session that asked a question ends the wait with 8.
//
// evidence: internal/session/chief.md:28, the chief answers on exit 8.
func TestWaitNeedsYou(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	if r := op1.Op(t, "send", name, "standin sh "+"'"+strings.ReplaceAll(fx.Bin("op"), "'", `'\''`)+"'"+" ask are-we-there"); r.Exit != 0 {
		t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 8 {
		t.Fatalf("exit %d, want 8: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

// TestWaitStalled: a session held with no output past --stall ends the wait with 9.
//
// evidence: internal/session/chief.md:29, the chief peeks and nudges on exit 9.
func TestWaitStalled(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t, fx.Flags("--stall", "2s"))
	op1.Hold(t, name)
	if r := op1.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 9 {
		t.Fatalf("exit %d, want 9: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

// TestWaitDead: a session whose tool crashed ends the wait with 10.
//
// evidence: internal/session/chief.md:30, the chief resumes on exit 10.
func TestWaitDead(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	// The tool reads the message and exits at once: the node must still report the send as delivered.
	if r := op1.Op(t, "send", name, "standin crash"); r.Exit != 0 {
		t.Fatalf("send: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 10 {
		t.Fatalf("exit %d, want 10: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}
