// Package channel certifies the channels of the mesh through the op binary. loopnet's tests are here; the
// Tailscale wire tests in e2e/wire call the same table with their own timing.
package channel

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// Timing is how long each property may take: seconds on loopnet, longer on a real tailnet.
type Timing struct {
	Online  time.Duration // a node that joined is listed online
	Offline time.Duration // a node that left is listed offline
	Killed  time.Duration // a node that was killed is listed offline
	Back    time.Duration // a node that started again is listed online
	Settle  time.Duration // a call between nodes shows its effect
}

// Loop is loopnet's timing.
var Loop = Timing{Online: 3 * time.Second, Offline: 3 * time.Second, Killed: 5 * time.Second, Back: 10 * time.Second, Settle: 30 * time.Second}

// peerState is the state op node ls on from gives the node row named name, or "" when there is none.
func peerState(t *testing.T, from *fx.Node, name string) string {
	t.Helper()
	r := from.Op(t, "node", "ls", "--json")
	if r.Exit != 0 {
		t.Fatalf("ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Hosts []struct{ Name, Kind, State string }
	}
	r.JSON(t, &doc)
	for _, h := range doc.Hosts {
		if h.Kind == "node" && h.Name == name {
			return h.State
		}
	}
	return ""
}

func waitState(t *testing.T, from *fx.Node, name, want string, d time.Duration) {
	t.Helper()
	var last string
	end := time.Now().Add(d)
	for {
		if last = peerState(t, from, name); last == want {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s is %q on %s after %s, want %q", name, last, from.Name, d, want)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Discovery: op node ls on op1 lists op2, op3 and a node started now online.
func Discovery(t *testing.T, tm Timing) {
	f := fx.Load(t)
	op1 := f.Node(0)
	n := f.StartNode(t, "op4")
	for _, name := range []string{f.Node(1).Name, f.Node(2).Name, n.Name} {
		waitState(t, op1, name, "online", tm.Online)
	}
}

// Identity: op2 gives a connection from op1 the device WhoIs returns for it, and op node top on op2 lists
// that device on its tailnet connections.
func Identity(t *testing.T, tm Timing) {
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	w := op2.Session(t)
	op1.Bg(t, "peek", op2.Name+"/"+w, "--follow")
	want := "op-" + op1.Name
	fx.Eventually(t, tm.Settle, func() bool {
		r := op2.Op(t, "node", "top", "--json")
		if r.Exit != 0 {
			t.Fatalf("node top: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var doc struct {
			Connections []struct{ Carrier, Device string }
		}
		r.JSON(t, &doc)
		for _, c := range doc.Connections {
			if c.Carrier == "tailnet" && c.Device == want {
				return true
			}
		}
		return false
	})
}

// Forward: op ps reaches op2, and a send of about 1 MiB is delivered.
func Forward(t *testing.T, tm Timing) {
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	w := op2.Session(t)
	if r := op1.Op(t, "ps", op2.Name); r.Exit != 0 {
		t.Fatalf("ps: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	big := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(big, []byte(strings.Repeat("x", 1<<20-16384)), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := op1.Op(t, "send", op2.Name+"/"+w, "--file", big); r.Exit != 0 {
		t.Fatalf("1 MiB send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	fx.Eventually(t, tm.Settle, func() bool {
		r := op1.Op(t, "peek", op2.Name+"/"+w, "-n", "1")
		if r.Exit != 0 {
			t.Fatalf("peek: exit %d: %s", r.Exit, r.Stderr)
		}
		return r.Stdout != ""
	})
}

// Leave: op node leave on a loopnet node leaves its configured row on op1 with state unknown, and op node down on it exits 0; a plain op node down
// leaves a node listed offline.
func Leave(t *testing.T, tm Timing) {
	f := fx.Load(t)
	op1 := f.Node(0)
	n := f.StartNode(t, "op4")
	waitState(t, op1, n.Name, "online", tm.Online)
	if r := n.Op(t, "node", "down"); r.Exit != 0 {
		t.Fatalf("node down: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	waitState(t, op1, n.Name, "offline", tm.Offline)
	if f.Tailscale() {
		return
	}
	m := f.StartNode(t, "op5")
	waitState(t, op1, m.Name, "online", tm.Online)
	if r := m.Op(t, "node", "leave"); r.Exit != 0 {
		t.Fatalf("node leave: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	// The reply comes before the node closes its tailnet and drops its registry entry; the chief keeps its configured row, state unknown, after it, later under load.
	waitState(t, op1, m.Name, "unknown", tm.Settle)
	if r := m.Op(t, "node", "down"); r.Exit != 0 {
		t.Fatalf("node down after node leave: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

// Rejoin: a node killed with SIGKILL and started again comes back under the same name.
func Rejoin(t *testing.T, tm Timing) {
	f := fx.Load(t)
	op1 := f.Node(0)
	n := f.StartNode(t, "op4")
	waitState(t, op1, n.Name, "online", tm.Online)
	r := n.Op(t, "node", "up", "--json")
	if r.Exit != 0 {
		t.Fatalf("node up: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d struct{ PID int }
	r.JSON(t, &d)
	if d.PID == 0 {
		t.Fatalf("no pid in %s", r.Stdout)
	}
	if err := syscall.Kill(d.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitState(t, op1, n.Name, "offline", tm.Killed)
	if r := n.Op(t, "node", "up"); r.Exit != 0 {
		t.Fatalf("node up after kill: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	waitState(t, op1, n.Name, "online", tm.Back)
}
