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

// TestLoopMCPListener: a node that runs an MCP for the chief serves its listener plain, with no certificate, on either channel.
// evidence: story 29b, the MCP listener was refused on loopnet ("HTTPS is off on the tailnet"), which blocked op mcp bridge.
func TestLoopMCPListener(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	n := f.StartNode(t, "op4")
	chief, name := f.Node(0), fx.Name(t, "chan")
	chief.MustOp(t, "mcp", "add", name, "--node", n.Name, "--", f.Standin, "mcp")
	t.Cleanup(func() { chief.Op(t, "mcp", "rm", name) })
	chief.MustOp(t, "node", "sync", n.Name)
	var state, errText string
	fx.Eventually(t, 30*time.Second, func() bool {
		var doc struct {
			Listener struct{ State, Error string } `json:"listener"`
		}
		n.MustOpJSON(t, &doc, "mcp", "ls", "--json")
		state, errText = doc.Listener.State, doc.Listener.Error
		return state == "listening"
	})
	if errText != "" {
		t.Fatalf("listening with error %q", errText)
	}
}
