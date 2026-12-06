// Package wire holds the tests that need the dev tailnet: the shared channel table on Tailscale, and op setup.
package wire

// verb: setup
// set: wire
// owns: internal/cli/setup/, internal/tsapi/, internal/peernet/tsnet/, internal/peernet/peernet.go

import (
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/channel"
	"barelyworkingcode/operator/e2e/fx"
)

// tailnet is the timing of the shared table on a real tailnet.
var tailnet = channel.Timing{Online: 60 * time.Second, Offline: 90 * time.Second, Killed: 90 * time.Second, Back: 90 * time.Second, Settle: 90 * time.Second}

// onTailnet fails the test unless the run's nodes are on the dev tailnet. This set is what --full --net tailscale runs.
func onTailnet(t *testing.T) {
	t.Helper()
	if !fx.Load(t).Tailscale() {
		t.Fatal("the nodes are on loopnet: run with optest run --pkg ./e2e/wire --net tailscale")
	}
}

// evidence: Tailscale wire set (story 11): the loopnet property "Discovery" on a real tailnet.
func TestTailDiscovery(t *testing.T) {
	t.Parallel()
	onTailnet(t)
	channel.Discovery(t, tailnet)
}

// evidence: Tailscale wire set (story 11): the loopnet property "Identity" on a real tailnet.
func TestTailIdentity(t *testing.T) {
	t.Parallel()
	onTailnet(t)
	channel.Identity(t, tailnet)
}

// evidence: Tailscale wire set (story 11): the loopnet property "Forward" on a real tailnet.
func TestTailForward(t *testing.T) {
	t.Parallel()
	onTailnet(t)
	channel.Forward(t, tailnet)
}

// evidence: Tailscale wire set (story 11): the loopnet property "Leave" on a real tailnet.
func TestTailLeave(t *testing.T) {
	t.Parallel()
	onTailnet(t)
	channel.Leave(t, tailnet)
}

// evidence: Tailscale wire set (story 11): the loopnet property "Rejoin" on a real tailnet.
func TestTailRejoin(t *testing.T) {
	t.Parallel()
	onTailnet(t)
	channel.Rejoin(t, tailnet)
}

// TestSetupOK needs the dev tailnet: the two OAuth secrets go in on stdin, as op setup asks for them. The node
// joins as optest-<run>-<dir>, so the run's device sweep removes it. A missing credential is a failure.
func TestSetupOK(t *testing.T) {
	t.Parallel()
	stdin := fx.WireSecret(t) + "\n" + fx.WireChiefSecret(t) + "\n"
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	r := n.MustOpStdin(t, stdin, "setup", "--json", "--name", n.Name)
	var doc struct {
		Steps  []struct{ Step, State string }
		Device string
	}
	r.JSON(t, &doc)
	if doc.Device == "" || len(doc.Steps) == 0 {
		t.Fatalf("no device or steps in %s", r.Stdout)
	}
	var left struct {
		Left          bool
		DeviceDeleted bool `json:"device_deleted"`
	}
	if r := n.MustOpJSON(t, &left, "node", "leave", "--json"); !left.Left || !left.DeviceDeleted {
		t.Fatalf("node leave: want left and device_deleted: %s", r.Stdout)
	}
	t.Run("chief", func(t *testing.T) {
		c := fx.Load(t).StartNode(t, "op5", fx.NoJoin())
		c.StartChief(t)
		p := c.AsSessionStartIn(t, "chief", stdin, "setup", "--json", "--name", c.Name)
		id := c.WaitAsk(t, "chief", "op setup")
		c.MustOp(t, "owner", "approve", id)
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("the chief's setup after the owner's yes: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	})
}
