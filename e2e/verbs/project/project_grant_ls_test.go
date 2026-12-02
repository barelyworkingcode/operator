package project

// verb: project grant ls
// owns: internal/cli/project/grant.go, internal/mcp/

import (
	"reflect"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestProjectGrantLsOK(t *testing.T) {
	// Serial: the MCP registry and the grant file are one file per node.
	op1 := fx.Load(t).Node(0)
	name, m := fx.Name(t, "pgs"), fx.Name(t, "pgsm")
	addMCP(t, op1, m, "--context-schema")
	create(t, op1, name, "--dir", t.TempDir(), "--tool", "claude")
	grantCredential(t, op1, name, m, "--read", "--context", "mail_accounts=Acme", "--context", "calendars=Acme*,Work")
	want := map[string][]string{"calendars": {"Acme*", "Work"}, "mail_accounts": {"Acme"}}
	if got := rules(t, op1, name); len(got) != 1 || got[0].MCP != m || !reflect.DeepEqual(got[0].Context, want) {
		t.Fatalf("project grant ls --json: %+v", got)
	}
	r := op1.Op(t, "project", "grant", "ls", name)
	if r.Exit != 0 || !strings.Contains(r.Stdout, m) || strings.Contains(r.Stdout, "opmcp_") {
		t.Fatalf("text project grant ls: exit %d", r.Exit)
	}
	var line string
	for _, l := range strings.Split(r.Stdout, "\n") {
		if strings.Contains(l, m) {
			line = strings.TrimRight(l, " \r")
		}
	}
	if !strings.HasSuffix(line, "  context calendars=Acme*,Work; mail_accounts=Acme") {
		t.Fatalf("text project grant ls: the rule line shows no context: %q", line)
	}
}
