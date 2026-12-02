// Package node holds the verb tests of internal/cli/node and internal/node.
package node

// verb: node pipe
// owns: internal/cli/node/node.go, internal/node/channel.go, internal/node/peer.go

import (
	"encoding/json"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestNodePipeOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).Node(0)
	hello := `{"id":"1","type":"request","method":"hello","params":{"proto":9,"min_proto":9,"op_version":"","commit":""}}` + "\n"
	r := n.OpStdin(t, hello, "node", "pipe")
	if r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	line := strings.SplitN(r.Stdout, "\n", 2)[0]
	var f struct {
		ID     string
		Type   string
		Result map[string]any
	}
	if err := json.Unmarshal([]byte(line), &f); err != nil {
		t.Fatalf("not a frame: %v: %s", err, r.Stdout)
	}
	if f.ID != "1" || f.Type != "response" || f.Result == nil {
		t.Fatalf("not a hello response: %s", line)
	}
}
