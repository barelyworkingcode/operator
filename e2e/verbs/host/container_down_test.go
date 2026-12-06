package host

// verb: container down
// owns: internal/cli/host/host.go

import (
	_ "embed"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

//go:embed testdata/TestContainerDownOK.golden
var testContainerDownOKGolden string

// TestContainerDownOK: up stops at the dial of the container's node on the fake engine, so its exit is not asserted;
// down's own dial fails too, which is only a warning.
func TestContainerDownOK(t *testing.T) {
	// Not parallel: modifies the shared node's hosts.json.
	f := fx.Load(t)
	n := f.Node(0)
	name := f.Host(t)
	n.Op(t, "container", "up", name)
	n.MustOp(t, "container", "down", name)
	if d := showHost(t, n, name); d.State != "stopped" {
		t.Fatalf("state %q, want stopped", d.State)
	}
	fx.Golden(t, testContainerDownOKGolden, fx.EngineCalls(t, name), map[string]string{name: "<host>", fx.Template(t): "<tmpl>"})
}
