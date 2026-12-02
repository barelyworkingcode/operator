// Package service holds the verb tests of internal/cli/service (add, ls, rm, test).
package service

// verb: service add
// owns: internal/cli/service/, internal/service/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type entry struct {
	Interface string   `json:"interface"`
	Cmd       []string `json:"cmd"`
	In        []string `json:"in"`
}

// list is op service ls --json (optionally --host) as a map by interface.
func list(t *testing.T, n *fx.Node, host ...string) map[string]entry {
	t.Helper()
	args := []string{"service", "ls", "--json"}
	if len(host) > 0 {
		args = append(args, "--host", host[0])
	}
	r := n.Op(t, args...)
	if r.Exit != 0 {
		t.Fatalf("service ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Services []entry `json:"services"`
	}
	r.JSON(t, &doc)
	m := map[string]entry{}
	for _, s := range doc.Services {
		m[s.Interface] = s
	}
	return m
}

// add offers an upper-casing service (tr a-z A-Z through sh: the command's stdin and stdout are null) and removes it when the test ends.
func add(t *testing.T, n *fx.Node, iface string) {
	t.Helper()
	r := n.Op(t, "service", "add", iface, "--in", "text/plain", "--out", "text/plain",
		"--cmd", "/bin/sh", "--arg", "-c", "--arg", `tr a-z A-Z < "$OP_INPUT" > "$OP_OUTPUT"`)
	if r.Exit != 0 {
		t.Fatalf("service add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "service", "rm", iface) })
}

func TestServiceAddOK(t *testing.T) {
	// Serial: services.json is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	iface := fx.Name(t, "sadd") + "/1"
	add(t, op1, iface)
	if s, ok := list(t, op1)[iface]; !ok || len(s.Cmd) == 0 || s.Cmd[0] != "/bin/sh" {
		t.Fatalf("service ls: %+v, want %s offered with /bin/sh", s, iface)
	}
}
