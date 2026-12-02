package nodemesh

// verb: node leave
// owns: internal/cli/nodemesh/node_leave.go, internal/mesh/join.go

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func readMesh(n *fx.Node) ([]byte, error) {
	return os.ReadFile(filepath.Join(n.Home, ".op", "mesh.json"))
}

func TestNodeLeaveOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	// The node is the chief node while it is off the mesh; it joins after its chief runs.
	n := f.StartNode(t, "op4", fx.NoJoin())
	n.StartChief(t)
	n.Join(t)
	op1 := f.Node(0)
	fx.Eventually(t, 30*time.Second, func() bool { return online(t, op1, n) })
	if _, err := readMesh(n); err != nil {
		t.Fatalf("mesh.json missing before leave: %v", err)
	}
	p := n.AsSessionStart(t, "chief", "node", "leave")
	id := n.WaitAsk(t, "chief", "op node leave")
	if _, err := readMesh(n); err != nil {
		t.Fatalf("mesh.json gone while the ask waits: %v", err)
	}
	if r := n.Op(t, "owner", "approve", id); r.Exit != 0 {
		t.Fatalf("owner approve %s: exit %d: %s%s", id, r.Exit, r.Stdout, r.Stderr)
	}
	if r := p.Wait(t); r.Exit != 0 {
		t.Fatalf("the chief's node leave after the owner's yes: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if _, err := readMesh(n); !os.IsNotExist(err) {
		t.Fatalf("mesh.json after leave: %v", err)
	}
	fx.Eventually(t, 30*time.Second, func() bool { return !online(t, op1, n) })
}
