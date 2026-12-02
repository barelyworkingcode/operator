// Package host holds the verb tests of internal/cli/host.
package host

// verb: container shell
// owns: internal/cli/host/host_shell.go, internal/node/shell.go

import (
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestContainerShellOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	peer := f.StartNode(t, "opsh", fx.ContainerNode(t)).Name
	fx.Eventually(t, 15*time.Second, func() bool {
		r := f.Node(0).Op(t, "node", "ls", "--json")
		return r.Exit == 0 && strings.Contains(r.Stdout, peer)
	})
	if r := f.Node(0).Op(t, "container", "add", "node", peer); r.Exit != 0 {
		t.Fatalf("container add node: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { f.Node(0).Op(t, "container", "rm", peer) })
	if r := f.Node(0).Op(t, "container", "shell", peer, "--", "true"); r.Exit != 0 {
		t.Fatalf("exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}
