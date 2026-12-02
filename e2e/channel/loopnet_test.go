package channel

// set: channel
// owns: internal/peernet/loopnet/, internal/peernet/peernet.go

import (
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestLoopDiscovery(t *testing.T) {
	t.Parallel()
	fx.LoopOnly(t, "the loopnet table; e2e/wire runs it on the tailnet")
	Discovery(t, Loop)
}

func TestLoopIdentity(t *testing.T) {
	t.Parallel()
	fx.LoopOnly(t, "the loopnet table; e2e/wire runs it on the tailnet")
	Identity(t, Loop)
}

func TestLoopForward(t *testing.T) {
	t.Parallel()
	fx.LoopOnly(t, "the loopnet table; e2e/wire runs it on the tailnet")
	Forward(t, Loop)
}

func TestLoopLeave(t *testing.T) {
	t.Parallel()
	fx.LoopOnly(t, "the loopnet table; e2e/wire runs it on the tailnet")
	Leave(t, Loop)
}

func TestLoopRejoin(t *testing.T) {
	t.Parallel()
	fx.LoopOnly(t, "the loopnet table; e2e/wire runs it on the tailnet")
	Rejoin(t, Loop)
}

// TestLoopMCPListener: a node on loopnet that holds an MCP serves its listener on the plain channel, with no
// certificate. On the Tailscale channel the same listener stays on HTTPS; the tailnet's HTTPS-off refusal is not
// testable without a tailnet.
// evidence: story 29b, the MCP listener was refused on loopnet ("HTTPS is off on the tailnet"), which blocked op mcp bridge.
func TestLoopMCPListener(t *testing.T) {
	t.Parallel()
	fx.LoopOnly(t, "asserts the plain listener; on the tailnet it is HTTPS")
	f := fx.Load(t)
	n := f.StartNode(t, "op4")
	if r := n.Op(t, "mcp", "add", "chan", "--", f.Standin, "mcp"); r.Exit != 0 {
		t.Fatalf("mcp add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var state, errText string
	fx.Eventually(t, 30*time.Second, func() bool {
		r := n.Op(t, "mcp", "ls", "--json")
		var doc struct {
			Listener struct{ State, Error string } `json:"listener"`
		}
		r.JSON(t, &doc)
		state, errText = doc.Listener.State, doc.Listener.Error
		return state == "listening"
	})
	if errText != "" {
		t.Fatalf("listening with error %q", errText)
	}
}
