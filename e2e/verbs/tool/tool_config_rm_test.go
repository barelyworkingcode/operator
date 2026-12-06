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
		n.MustOp(t, "tool", "config", "add", tool, c)
	}
}

func TestToolConfigRmOK(t *testing.T) {
	// Serial: modifies tools on the shared fixture node.
	op1 := fx.Load(t).Node(0)
	name := addPi(t, op1, "tcrm")
	addConfigs(t, op1, name, "ubuntu", "anthropic")
	op1.MustOp(t, "tool", "config", "rm", name, "anthropic")
	if got, _ := record1(t, op1, name); len(got.Configs) != 1 || got.Default != "ubuntu" {
		t.Fatalf("rm of a non-default changed more: %+v", got)
	}
	op1.MustOp(t, "tool", "config", "rm", name, "ubuntu")
	if got, ok := record1(t, op1, name); !ok || len(got.Configs) != 0 || got.Default != "" {
		t.Fatalf("rm of the last configuration left %+v", got)
	}
	configRmNamesSessions(t, op1)
}

func configRmNamesSessions(t *testing.T, op1 *fx.Node) {
	t.Helper()
	tool := fx.Name(t, "crmt")
	op1.AddTool(t, "local", tool, "--adapter", "claude", "--path", fx.Load(t).Standin)
	addConfigs(t, op1, tool, "keep", "drop")
	mine, theirs := startOn(t, op1, tool, "--config", "drop"), startOn(t, op1, tool, "--config", "keep")
	op1.WaitState(t, mine, "idle")
	op1.WaitState(t, theirs, "idle")
	var doc struct {
		Affected []string `json:"affected"`
	}
	r := op1.MustOpJSON(t, &doc, "tool", "config", "rm", tool, "drop", "--json")
	if !strings.Contains(r.Stdout, mine) || strings.Contains(r.Stdout, theirs) {
		t.Fatalf("config rm does not name exactly the configuration's session (%s, not %s): %s", mine, theirs, r.Stdout)
	}
	if len(doc.Affected) != 1 {
		t.Fatalf("config rm --json affected %v, want one session: %s", doc.Affected, r.Stdout)
	}
}
