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
	// Not parallel: op writes hosts.json with no lock, so two host adds at once lose one.
	f := fx.Load(t)
	n := f.Node(0)
	name := f.Host(t)
	n.Op(t, "container", "up", name)
	if out, err := exec.Command("docker", "inspect", "-f", "{{.State.Running}}", name).Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		t.Fatalf("docker inspect %s: running %q, %v, want true", name, out, err)
	}
	fx.Golden(t, testContainerUpOKGolden, fx.EngineCalls(t, name), map[string]string{name: "<host>", fx.Template(t): "<tmpl>"})
}
