package project

// verb: project set
// owns: internal/cli/project/project.go, internal/project/

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestProjectSetOK(t *testing.T) {
	// Serial: projects.json is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "pset")
	create(t, op1, name, "--dir", t.TempDir(), "--tool", "claude")
	next := t.TempDir()
	if r := op1.Op(t, "project", "set", name, "--dir", next); r.Exit != 0 {
		t.Fatalf("project set: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := show(t, op1, name); got.Dir != next {
		t.Fatalf("project show dir %q, want %q", got.Dir, next)
	}
	termDir := t.TempDir()
	if r := op1.OpNoLogin(t, "project", "set", name, "--dir", termDir); r.Exit != 0 {
		t.Fatalf("project set with no login: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := show(t, op1, name); got.Dir != termDir {
		t.Fatalf("project show dir %q after no-login set, want %q", got.Dir, termDir)
	}
	if r := op1.Op(t, "project", "set", name, "--workers", "container"); r.Exit != 0 {
		t.Fatalf("project set --workers container: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := workersField(t, op1, name); got != "container" {
		t.Fatalf("project show workers %q, want container", got)
	}
	if r := op1.Op(t, "project", "show", name); r.Exit != 0 || !strings.Contains(r.Stdout, "workers: container") {
		t.Fatalf("project show text lacks %q: exit %d: %s%s", "workers: container", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "project", "set", name, "--no-container"); r.Exit != 0 {
		t.Fatalf("project set --no-container: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := workersField(t, op1, name); got != "container" {
		t.Fatalf("--no-container changed workers to %q, want container", got)
	}
	if r := op1.Op(t, "project", "set", name, "--workers", "inherit"); r.Exit != 0 {
		t.Fatalf("project set --workers inherit: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := workersField(t, op1, name); got != "" {
		t.Fatalf("project show workers %q after inherit, want the key absent", got)
	}
	if r := op1.Op(t, "project", "show", name); r.Exit != 0 || !strings.Contains(r.Stdout, "workers: inherit") {
		t.Fatalf("project show text lacks %q: exit %d: %s%s", "workers: inherit", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "project", "set", name, "--workers", "vm"); r.Exit != 0 {
		t.Fatalf("project set --workers vm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := workersField(t, op1, name); got != "vm" {
		t.Fatalf("project show workers %q, want vm", got)
	}
	if r := op1.Op(t, "project", "show", name); r.Exit != 0 || !strings.Contains(r.Stdout, "workers: vm") {
		t.Fatalf("project show text lacks %q: exit %d: %s%s", "workers: vm", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "project", "set", name, "--hosts", "lab1,lab2"); r.Exit != 0 {
		t.Fatalf("project set --hosts: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got, _ := projectRecord(t, op1, name)["allowed_hosts"].([]any); len(got) != 2 || got[0] != "lab1" || got[1] != "lab2" {
		t.Fatalf("project show allowed_hosts %v, want [lab1 lab2]", got)
	}
	if r := op1.Op(t, "project", "show", name); r.Exit != 0 || !strings.Contains(r.Stdout, "allowed hosts: lab1, lab2") {
		t.Fatalf("project show text lacks %q: exit %d: %s%s", "allowed hosts: lab1, lab2", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "project", "set", name, "--hosts", ""); r.Exit != 0 {
		t.Fatalf("project set --hosts '': exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if v, ok := projectRecord(t, op1, name)["allowed_hosts"]; ok {
		t.Fatalf("project show allowed_hosts %v after clear, want the key absent", v)
	}
	if r := op1.Op(t, "project", "show", name); r.Exit != 0 || strings.Contains(r.Stdout, "allowed hosts:") {
		t.Fatalf("project show text still has allowed hosts after clear: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	// A record with container fields migrates to workers in one write: host and mode go, workers is set.
	mig := fx.Name(t, "psetm")
	create(t, op1, mig, "--dir", t.TempDir(), "--tool", "claude", "--mode", "ephemeral")
	if _, ok := projectRecord(t, op1, mig)["mode"]; !ok {
		t.Fatalf("project %s created with --mode ephemeral has no mode field", mig)
	}
	if r := op1.Op(t, "project", "set", mig, "--workers", "container"); r.Exit != 0 {
		t.Fatalf("project set --workers container on a container host: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	rec := projectRecord(t, op1, mig)
	if rec["workers"] != "container" {
		t.Fatalf("migrated project workers %v, want container", rec["workers"])
	}
	for _, k := range []string{"host", "mode", "isolation", "template"} {
		if v, ok := rec[k]; ok {
			t.Fatalf("migrated project still has %s %v", k, v)
		}
	}
	// Legacy unscoped record shows scope: unset and hint; set --scope global --dir "" converts it.
	leg, pfile := fx.Name(t, "psleg"), filepath.Join(op1.Home, ".op", "projects.json")
	create(t, op1, leg, "--dir", t.TempDir(), "--tool", "claude", "--git-url", "https://github.com/acme/app")
	var pf map[string]any
	b, _ := os.ReadFile(pfile)
	_ = json.Unmarshal(b, &pf)
	for _, raw := range pf["projects"].([]any) {
		if m, _ := raw.(map[string]any); m["name"] == leg {
			delete(m, "scope")
			delete(m, "node")
		}
	}
	b, _ = json.Marshal(pf)
	_ = os.WriteFile(pfile, b, 0o600)
	if r := op1.Op(t, "project", "ls"); r.Exit != 0 || !strings.Contains(r.Stdout, "scope: unset") {
		t.Fatalf("project ls legacy: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "project", "show", leg); r.Exit != 0 || !strings.Contains(r.Stdout, "op project set "+leg+" --scope global|local") {
		t.Fatalf("project show legacy hint: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "project", "set", leg, "--scope", "global", "--dir", "", "--nodes", "op2,op3"); r.Exit != 0 {
		t.Fatalf("project set --scope global: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if g := show(t, op1, leg); g.Scope != "global" || g.Dir != "" || g.Tool != "claude" || !slices.Equal(g.Nodes, []string{"op2", "op3"}) {
		t.Fatalf("converted legacy project: %+v", g)
	}
	if r := op1.Op(t, "project", "set", leg, "--nodes", ""); r.Exit != 0 || len(show(t, op1, leg).Nodes) != 0 {
		t.Fatalf("project set --nodes '': exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

// evidence: container worker ran from a template with no Go toolchain and could not git commit.
func TestProjectSetWorkerTemplate(t *testing.T) {
	// Serial: projects.json is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "pswt")
	create(t, op1, name, "--dir", t.TempDir(), "--tool", "claude")
	field := func() string {
		v, _ := projectRecord(t, op1, name)["worker_template"].(string)
		return v
	}
	if r := op1.Op(t, "project", "set", name, "--worker-template", "operator-dev"); r.Exit != 0 {
		t.Fatalf("project set --worker-template: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := field(); got != "operator-dev" {
		t.Fatalf("project show worker_template %q, want operator-dev", got)
	}
	if r := op1.Op(t, "project", "set", name, "--no-container"); r.Exit != 0 {
		t.Fatalf("project set --no-container: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := field(); got != "operator-dev" {
		t.Fatalf("--no-container changed worker_template to %q, want operator-dev", got)
	}
	if r := op1.Op(t, "project", "set", name, "--worker-template", ""); r.Exit != 0 {
		t.Fatalf("project set --worker-template '': exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := field(); got != "" {
		t.Fatalf("worker_template %q after clearing, want the key absent", got)
	}
}

// projectRecord returns the project's JSON record as a map.
func projectRecord(t *testing.T, n *fx.Node, name string) map[string]any {
	t.Helper()
	r := n.Op(t, "project", "show", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("project show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Project map[string]any `json:"project"`
	}
	r.JSON(t, &doc)
	return doc.Project
}

// workersField returns the workers value of the project's JSON record, or "" when the key is absent.
func workersField(t *testing.T, n *fx.Node, name string) string {
	t.Helper()
	r := n.Op(t, "project", "show", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("project show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Project map[string]any `json:"project"`
	}
	r.JSON(t, &doc)
	v, ok := doc.Project["workers"]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	if s == "" {
		t.Fatalf("workers key present but empty: %v", v)
	}
	return s
}
