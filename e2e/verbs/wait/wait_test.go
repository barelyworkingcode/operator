// Package wait holds the verb tests of internal/cli/wait.
package wait

// verb: wait
// owns: internal/cli/wait/, internal/session/wait.go, internal/session/wait_async.go, internal/session/stall.go, internal/session/manager.go

import (
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestWaitOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	op1.MustOp(t, "send", name, "hello")
	op1.MustOp(t, "wait", name, "--timeout", "30s")
	// The node's own name reaches the same session as the bare name.
	op1.MustOp(t, "wait", op1.Name+"/"+name, "--timeout", "30s")
	// A bare name held only on another node is found on the mesh.
	op2 := fx.Load(t).Node(1)
	remote := op2.Session(t)
	op1.MustOp(t, "wait", remote, "--timeout", "30s")
	// A bare number is seconds.
	op1.MustOp(t, "wait", name, "--timeout", "30")
}

// TestWaitNeedsYou: a session that asked a question ends the wait with 8.
//
// evidence: internal/session/chief.md:28, the chief answers on exit 8.
func TestWaitNeedsYou(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	op1.MustOp(t, "send", name, "standin sh "+"'"+strings.ReplaceAll(fx.Bin("op"), "'", `'\''`)+"'"+" ask are-we-there")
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
	// A worker's stall is reported only: the node does not stop it.
	if row, ok := op1.Ps(t, name); !ok || row.State != "stalled" {
		t.Fatalf("worker after its stall: %+v, want stalled", row)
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
	op1.MustOp(t, "send", name, "standin crash")
	if r := op1.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 10 {
		t.Fatalf("exit %d, want 10: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

// TestWaitAsync: op wait --async returns at once, and the node sends the calling session one notice: wait when the
// target is idle, dead, on a peer, or still busy when --timeout passes.
//
// evidence: agy chiefs stayed busy for 8-20 minutes while a background op wait held their turn open.
func TestWaitAsync(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	idle := op1.Session(t)
	op1.MustOp(t, "send", idle, "hello")
	op1.MustOp(t, "wait", idle, "--timeout", "30s")
	dead := op1.Session(t)
	op1.MustOp(t, "send", dead, "standin crash")
	held := op1.Session(t)
	op1.Hold(t, held)
	remote := op2.Name + "/" + op2.Session(t)

	want := map[string]string{"local/" + idle: "answered", "local/" + dead: "dead", remote: "answered", "local/" + held: "timeout"}
	for _, args := range [][]string{{"local/" + idle}, {"local/" + dead}, {remote}, {"local/" + held, "--timeout", "2s"}} {
		var res struct{ Target string }
		op1.MustAsWorker(t, "chief", append(append([]string{"wait"}, args...), "--async", "--json")...).JSON(t, &res)
		if want[res.Target] == "" {
			t.Fatalf("op wait %s --async: target %q", args[0], res.Target)
		}
	}
	missing := func() []string {
		peek := op1.Op(t, "peek", "chief", "-n", "1000").Stdout
		var out []string
		for target, outcome := range want {
			if !strings.Contains(peek, target+": "+outcome) {
				out = append(out, target+": "+outcome)
			}
		}
		return out
	}
	fx.Eventually(t, 60*time.Second, func() bool { return len(missing()) == 0 })
}
