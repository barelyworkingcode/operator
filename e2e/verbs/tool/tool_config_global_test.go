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
	// Serial: the store is one file per node; parallel writers lose each other's entries.
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	name, sess := fx.Name(t, "tcglob"), fx.Name(t, "tcgs")
	must := func(r fx.Result, what string) fx.Result {
		t.Helper()
		if r.Exit != 0 {
			t.Fatalf("%s: exit %d: %s%s", what, r.Exit, r.Stdout, r.Stderr)
		}
		return r
	}
	must(op1.Op(t, "tool", "add", "local", name, "--adapter", "pi", "--path", f.Standin), "tool add local")
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", name) })
	must(op1.Op(t, "tool", "config", "add", name, "ubuntu", "--model", "m1", "--default"), "tool config add")
	must(op1.Op(t, "node", "sync", op2.Name), "node sync")
	for _, r := range []fx.Result{must(op1.Op(t, "tool", "ls", op2.Name, "--json"), "chief tool ls"), must(op2.Op(t, "tool", "ls", "--json"), "peer tool ls")} {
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
	must(op1.Op(t, "start", op2.Name, name, "--config", "ubuntu", "--dir", t.TempDir(), "--name", sess), "start on peer")
	op2.WaitState(t, sess, "idle")
	var ps struct {
		Sessions []struct{ Name, Config string }
	}
	op2.Op(t, "ps", "local", "--json").JSON(t, &ps)
	found := false
	for _, s := range ps.Sessions {
		if s.Name == sess {
			found = true
			if s.Config != "ubuntu" {
				t.Fatalf("op2 ps config %q, want ubuntu", s.Config)
			}
		}
	}
	if !found {
		t.Fatalf("session %s not in op2 ps", sess)
	}
	var rm struct{ Affected []string }
	r := must(op1.Op(t, "tool", "config", "rm", name, "ubuntu", "--json"), "tool config rm")
	r.JSON(t, &rm)
	if len(rm.Affected) != 1 || !strings.Contains(rm.Affected[0], sess) {
		t.Fatalf("tool config rm affected %v, want %s on %s: %s", rm.Affected, sess, op2.Name, r.Stdout)
	}
}
