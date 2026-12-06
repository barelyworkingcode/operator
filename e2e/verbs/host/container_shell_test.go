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
	f.Node(0).MustOp(t, "container", "add", "node", peer)
	t.Cleanup(func() { f.Node(0).Op(t, "container", "rm", peer) })
	f.Node(0).MustOp(t, "container", "shell", peer, "--", "true")
}
