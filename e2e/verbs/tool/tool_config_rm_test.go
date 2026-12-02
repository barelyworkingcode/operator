package tool

// verb: tool config rm
// owns: internal/cli/tool/config.go, internal/hosts/hosts.go, internal/session/tools.go

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func addConfigs(t *testing.T, n *fx.Node, tool string, names ...string) {
	t.Helper()
	for _, c := range names {
		if r := n.Op(t, "tool", "config", "add", tool, c); r.Exit != 0 {
			t.Fatalf("config add %s: exit %d: %s%s", c, r.Exit, r.Stdout, r.Stderr)
		}
	}
}

func TestToolConfigRmOK(t *testing.T) {
	// Serial: the store is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name := addPi(t, op1, "tcrm")
	addConfigs(t, op1, name, "ubuntu", "anthropic")
	if r := op1.Op(t, "tool", "config", "rm", name, "anthropic"); r.Exit != 0 {
		t.Fatalf("rm non-default: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got, _ := record1(t, op1, name); len(got.Configs) != 1 || got.Default != "ubuntu" {
		t.Fatalf("rm of a non-default changed more: %+v", got)
	}
	if r := op1.Op(t, "tool", "config", "rm", name, "ubuntu"); r.Exit != 0 {
		t.Fatalf("rm last: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got, ok := record1(t, op1, name); !ok || len(got.Configs) != 0 || got.Default != "" {
		t.Fatalf("rm of the last configuration left %+v", got)
	}
	configRmNamesSessions(t, op1)
}

func configRmNamesSessions(t *testing.T, op1 *fx.Node) {
	t.Helper()
	tool := fx.Name(t, "crmt")
	if r := op1.Op(t, "tool", "add", "local", tool, "--adapter", "claude", "--path", fx.Load(t).Standin); r.Exit != 0 {
		t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", tool) })
	addConfigs(t, op1, tool, "keep", "drop")
	mine, theirs := startOn(t, op1, tool, "--config", "drop"), startOn(t, op1, tool, "--config", "keep")
	op1.WaitState(t, mine, "idle")
	op1.WaitState(t, theirs, "idle")
	r := op1.Op(t, "tool", "config", "rm", tool, "drop", "--json")
	if r.Exit != 0 {
		t.Fatalf("config rm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if !strings.Contains(r.Stdout, mine) || strings.Contains(r.Stdout, theirs) {
		t.Fatalf("config rm does not name exactly the configuration's session (%s, not %s): %s", mine, theirs, r.Stdout)
	}
	var doc struct {
		Affected []string `json:"affected"`
	}
	r.JSON(t, &doc)
	if len(doc.Affected) != 1 {
		t.Fatalf("config rm --json affected %v, want one session: %s", doc.Affected, r.Stdout)
	}
}
