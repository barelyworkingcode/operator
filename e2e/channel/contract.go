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
	var doc struct {
		Hosts []struct{ Name, Kind, State string }
	}
	from.MustOpJSON(t, &doc, "node", "ls", "--json")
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
		var doc struct {
			Connections []struct{ Carrier, Device string }
		}
		op2.MustOpJSON(t, &doc, "node", "top", "--json")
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
	op1.MustOp(t, "ps", op2.Name)
	big := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(big, []byte(strings.Repeat("x", 1<<20-16384)), 0o644); err != nil {
		t.Fatal(err)
	}
	op1.MustOp(t, "send", op2.Name+"/"+w, "--file", big)
	fx.Eventually(t, tm.Settle, func() bool {
		return op1.MustOp(t, "peek", op2.Name+"/"+w, "-n", "1").Stdout != ""
	})
}

// Leave: op node leave on a loopnet node leaves its configured row on op1 with state unknown, and op node down on it exits 0; a plain op node down
// leaves a node listed offline.
func Leave(t *testing.T, tm Timing) {
	f := fx.Load(t)
	op1 := f.Node(0)
	n := f.StartNode(t, "op4")
	waitState(t, op1, n.Name, "online", tm.Online)
	n.MustOp(t, "node", "down")
	waitState(t, op1, n.Name, "offline", tm.Offline)
	if f.Tailscale() {
		return
	}
	m := f.StartNode(t, "op5")
	waitState(t, op1, m.Name, "online", tm.Online)
	m.MustOp(t, "node", "leave")
	// The reply comes before the node closes its tailnet and drops its registry entry; the chief keeps its configured row, state unknown, after it, later under load.
	waitState(t, op1, m.Name, "unknown", tm.Settle)
	m.MustOp(t, "node", "down")
}

// Rejoin: a node killed with SIGKILL and started again comes back under the same name.
func Rejoin(t *testing.T, tm Timing) {
	f := fx.Load(t)
	op1 := f.Node(0)
	n := f.StartNode(t, "op4")
	waitState(t, op1, n.Name, "online", tm.Online)
	var d struct{ PID int }
	r := n.MustOpJSON(t, &d, "node", "up", "--json")
	if d.PID == 0 {
		t.Fatalf("no pid in %s", r.Stdout)
	}
	if err := syscall.Kill(d.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitState(t, op1, n.Name, "offline", tm.Killed)
	n.MustOp(t, "node", "up")
	waitState(t, op1, n.Name, "online", tm.Back)
}
