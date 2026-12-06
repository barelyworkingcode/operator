package tool

// verb: tool config add
// owns: internal/cli/tool/config.go, internal/hosts/hosts.go, internal/session/tools.go

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// TestToolConfigGlobalOK verifies a global tool config added on the chief is listed for a node host, synced to the
// pinned peer, used by start on that peer, and reports the peer's session on rm.
// evidence: tool configurations are global on the chief and resolve on peer nodes without per-host copies.
func TestToolConfigGlobalOK(t *testing.T) {
	// Serial: modifies tools on the shared fixture node.
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	name, sess := fx.Name(t, "tcglob"), fx.Name(t, "tcgs")
	op1.AddTool(t, "local", name, "--adapter", "pi", "--path", f.Standin)
	op1.MustOp(t, "tool", "config", "add", name, "ubuntu", "--model", "m1", "--default")
	op1.MustOp(t, "node", "sync", op2.Name)
	for _, r := range []fx.Result{op1.MustOp(t, "tool", "ls", op2.Name, "--json"), op2.MustOp(t, "tool", "ls", "--json")} {
		var doc struct{ Tools []withConfigs }
		r.JSON(t, &doc)
		var got withConfigs
		for _, x := range doc.Tools {
			if x.Name == name {
				got = x
			}
		}
		if len(got.Configs) != 1 || got.Configs[0].Name != "ubuntu" || got.Default != "ubuntu" {
			t.Fatalf("tool ls: got %+v, want config ubuntu as default", got)
		}
	}
	t.Cleanup(func() { op1.Op(t, "kill", op2.Name+"/"+sess) })
	op1.MustOp(t, "start", op2.Name, name, "--config", "ubuntu", "--dir", t.TempDir(), "--name", sess)
	op2.WaitState(t, sess, "idle")
	if s := op2.MustPsRow(t, sess, "local"); s.Config != "ubuntu" {
		t.Fatalf("op2 ps config %q, want ubuntu", s.Config)
	}
	var rm struct{ Affected []string }
	r := op1.MustOpJSON(t, &rm, "tool", "config", "rm", name, "ubuntu", "--json")
	if len(rm.Affected) != 1 || !strings.Contains(rm.Affected[0], sess) {
		t.Fatalf("tool config rm affected %v, want %s on %s: %s", rm.Affected, sess, op2.Name, r.Stdout)
	}
}
