package host

// verb: container up
// owns: internal/cli/host/host.go, internal/cli/hostenv/, internal/cli/hostjoin/

import (
	_ "embed"
	"os/exec"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

//go:embed testdata/TestContainerUpOK.golden
var testContainerUpOKGolden string

// TestContainerUpOK stops at the dial of the container's node: the fake engine runs no op, so up's exit is not asserted.
func TestContainerUpOK(t *testing.T) {
	// Not parallel: modifies the shared node's hosts.json.
	f := fx.Load(t)
	n := f.Node(0)
	name := f.Host(t)
	// Add leaves the host running: take it down first, so up is what starts it.
	n.MustOp(t, "container", "down", name)
	if d := showHost(t, n, name); d.State != "stopped" {
		t.Fatalf("state %q after down, want stopped", d.State)
	}
	n.Op(t, "container", "up", name)
	if out, err := exec.Command("docker", "inspect", "-f", "{{.State.Running}}", name).Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		t.Fatalf("docker inspect %s: running %q, %v, want true", name, out, err)
	}
	fx.Golden(t, testContainerUpOKGolden, fx.EngineCalls(t, name), map[string]string{name: "<host>"})
}
