// Package nodemesh holds the verb tests of internal/cli/nodemesh.
package nodemesh

// verb: node join
// owns: internal/cli/nodemesh/node_join.go, internal/mesh/join.go

import (
	"path/filepath"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// online reports whether the node's name is listed online in viewer's ls.
func online(t *testing.T, viewer, target *fx.Node) bool {
	t.Helper()
	r := viewer.Op(t, "node", "ls", "--json")
	if r.Exit != 0 {
		return false
	}
	var d struct {
		Hosts []struct {
			Name string
			Mesh struct{ State string }
		}
	}
	r.JSON(t, &d)
	for _, h := range d.Hosts {
		if h.Name == target.Name && h.Mesh.State == "online" {
			return true
		}
	}
	return false
}

func TestNodeJoinOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	n := f.StartNode(t, "op4", fx.NoJoin())
	// The join is the verb under test; fx's own join step is skipped by NoJoin. One at a time: concurrent joins can share an address.
	wait := 30 * time.Second
	func() {
		defer fx.LockJoin()()
		if f.Tailscale() {
			// The same verb with a minted key, as the fixture joins on the dev tailnet.
			n.MustOpStdin(t, fx.JoinKey(t)+"\n", "node", "join", "--key-stdin", "--name", n.Name)
			wait = 90 * time.Second
		} else {
			n.MustOp(t, "node", "join", "--loop", filepath.Join(fx.Root(), "net"), "--name", n.Name)
		}
	}()
	op1 := f.Node(0)
	fx.Eventually(t, wait, func() bool { return online(t, op1, n) })
}
