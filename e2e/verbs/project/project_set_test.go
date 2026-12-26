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
	op1.MustOp(t, "project", "set", name, "--dir", next)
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
	op1.MustOp(t, "project", "set", name, "--workers", "container")
	if got := workersField(t, op1, name); got != "container" {
		t.Fatalf("project show workers %q, want container", got)
	}
	if r := op1.MustOp(t, "project", "show", name); !strings.Contains(r.Stdout, "workers: container") {
		t.Fatalf("project show text lacks %q: %s%s", "workers: container", r.Stdout, r.Stderr)
	}
	op1.MustOp(t, "project", "set", name, "--no-container")
	if got := workersField(t, op1, name); got != "container" {
		t.Fatalf("--no-container changed workers to %q, want container", got)
	}
	op1.MustOp(t, "project", "set", name, "--workers", "inherit")
	if got := workersField(t, op1, name); got != "" {
		t.Fatalf("project show workers %q after inherit, want the key absent", got)
	}
	if r := op1.MustOp(t, "project", "show", name); !strings.Contains(r.Stdout, "workers: inherit") {
		t.Fatalf("project show text lacks %q: %s%s", "workers: inherit", r.Stdout, r.Stderr)
	}
	op1.MustOp(t, "project", "set", name, "--workers", "vm")
	if got := workersField(t, op1, name); got != "vm" {
		t.Fatalf("project show workers %q, want vm", got)
	}
	if r := op1.MustOp(t, "project", "show", name); !strings.Contains(r.Stdout, "workers: vm") {
		t.Fatalf("project show text lacks %q: %s%s", "workers: vm", r.Stdout, r.Stderr)
	}
	op1.MustOp(t, "project", "set", name, "--hosts", "lab1,lab2")
	if got, _ := projectRecord(t, op1, name)["allowed_hosts"].([]any); len(got) != 2 || got[0] != "lab1" || got[1] != "lab2" {
		t.Fatalf("project show allowed_hosts %v, want [lab1 lab2]", got)
	}
	if r := op1.MustOp(t, "project", "show", name); !strings.Contains(r.Stdout, "allowed hosts: lab1, lab2") {
		t.Fatalf("project show text lacks %q: %s%s", "allowed hosts: lab1, lab2", r.Stdout, r.Stderr)
	}
	op1.MustOp(t, "project", "set", name, "--hosts", "")
	if v, ok := projectRecord(t, op1, name)["allowed_hosts"]; ok {
		t.Fatalf("project show allowed_hosts %v after clear, want the key absent", v)
	}
	if r := op1.MustOp(t, "project", "show", name); strings.Contains(r.Stdout, "allowed hosts:") {
		t.Fatalf("project show text still has allowed hosts after clear: %s%s", r.Stdout, r.Stderr)
	}
	op1.MustOp(t, "project", "set", name, "--mount", "--service", "sim-test/1")
	rec := projectRecord(t, op1, name)
	if got, _ := rec["services"].([]any); rec["mount"] != true || !slices.Equal(got, []any{"sim-test/1"}) {
		t.Fatalf("project show mount %v services %v, want true [sim-test/1]", rec["mount"], got)
	}
	if r := op1.Op(t, "project", "set", name, "--dir", "/srv/a/../b", "--mount"); r.Exit != 2 {
		t.Fatalf("project set --mount with .. in the folder: exit %d, want 2: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op1.MustOp(t, "project", "set", name, "--no-mount", "--no-service", "sim-test/1")
	rec = projectRecord(t, op1, name)
	if rec["mount"] != nil || rec["services"] != nil {
		t.Fatalf("project show mount %v services %v after removal, want the keys absent", rec["mount"], rec["services"])
	}
	// A record with container fields migrates to workers in one write: host and mode go, workers is set.
	mig := fx.Name(t, "psetm")
	create(t, op1, mig, "--dir", t.TempDir(), "--tool", "claude", "--mode", "ephemeral")
	if _, ok := projectRecord(t, op1, mig)["mode"]; !ok {
		t.Fatalf("project %s created with --mode ephemeral has no mode field", mig)
	}
	mcp := fx.Name(t, "psetmcp")
	addMCP(t, op1, mcp)
	op1.MustOp(t, "project", "grant", "add", mig, mcp, "--tool", "read_note")
	op1.MustOp(t, "project", "set", mig, "--workers", "container")
	if got := rules(t, op1, mig); len(got) != 1 || got[0].MCP != mcp || !slices.Equal(got[0].Tools, []string{"read_note"}) {
		t.Fatalf("project grant ls after the migration: %+v, want read_note of %s", got, mcp)
	}
	rec = projectRecord(t, op1, mig)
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
	if r := op1.MustOp(t, "project", "ls"); !strings.Contains(r.Stdout, "scope: unset") {
		t.Fatalf("project ls legacy: %s%s", r.Stdout, r.Stderr)
	}
	if r := op1.MustOp(t, "project", "show", leg); !strings.Contains(r.Stdout, "op project set "+leg+" --scope global|local") {
		t.Fatalf("project show legacy hint: %s%s", r.Stdout, r.Stderr)
	}
	op1.MustOp(t, "project", "set", leg, "--scope", "global", "--dir", "", "--nodes", "op2,op3")
	if g := show(t, op1, leg); g.Scope != "global" || g.Dir != "" || g.Tool != "claude" || !slices.Equal(g.Nodes, []string{"op2", "op3"}) {
		t.Fatalf("converted legacy project: %+v", g)
	}
	op1.MustOp(t, "project", "set", leg, "--nodes", "")
	if len(show(t, op1, leg).Nodes) != 0 {
		t.Fatalf("project set --nodes '' did not clear nodes")
	}
}

// A projects.json written before worker templates went away loads: the project shows and keeps its fields.
// evidence: op project show of a projects.json that still held worker_template and template keys.
func TestProjectSetEnv(t *testing.T) {
	// Serial: projects.json is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "pswt")
	create(t, op1, name, "--dir", t.TempDir(), "--tool", "claude")
	pfile := filepath.Join(op1.Home, ".op", "projects.json")
	var pf map[string]any
	b, err := os.ReadFile(pfile)
	if err != nil || json.Unmarshal(b, &pf) != nil {
		t.Fatalf("read projects.json: %v", err)
	}
	for _, raw := range pf["projects"].([]any) {
		if m, _ := raw.(map[string]any); m["name"] == name {
			m["worker_template"] = "operator-dev"
			m["template"] = "operator-dev"
		}
	}
	b, _ = json.Marshal(pf)
	if err := os.WriteFile(pfile, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := projectRecord(t, op1, name); rec["name"] != name || rec["tool"] != "claude" {
		t.Fatalf("project show with legacy worker_template: %v", rec)
	}
	op1.MustOp(t, "project", "ls")
	type envDoc struct {
		Project struct {
			Env *struct {
				CPUs   int               `json:"cpus"`
				Memory string            `json:"memory"`
				Base   struct{ Linux, MacOS string }
				Tools  map[string]string `json:"tools"`
				Setup  struct{ Linux, MacOS []string }
			} `json:"env"`
		} `json:"project"`
		EnvHash string `json:"env_hash"`
	}
	showEnv := func() (d envDoc) {
		t.Helper()
		op1.MustOpJSON(t, &d, "project", "show", name, "--json")
		return d
	}
	op1.MustOp(t, "project", "set", name, "--cpus", "4", "--memory", "6g", "--base-linux", "debian:trixie-slim", "--base-macos", "op-macos-base", "--env-tool", "go=1.27.4", "--env-tool", "jq=latest", "--setup-linux", "apt-get update")
	got := showEnv()
	if got.Project.Env == nil || got.Project.Env.CPUs != 4 || got.Project.Env.Memory != "6g" || got.Project.Env.Base.Linux != "debian:trixie-slim" || got.Project.Env.Base.MacOS != "op-macos-base" || got.Project.Env.Tools["go"] != "1.27.4" || got.Project.Env.Tools["jq"] != "latest" || !slices.Equal(got.Project.Env.Setup.Linux, []string{"apt-get update"}) || len(got.EnvHash) != 12 {
		t.Fatalf("project show env: %+v hash=%q", got.Project.Env, got.EnvHash)
	}
	firstHash := got.EnvHash
	op1.MustOp(t, "project", "set", name, "--cpus", "8")
	op1.MustOp(t, "project", "set", name, "--no-container")
	if got = showEnv(); got.Project.Env == nil || got.Project.Env.CPUs != 8 || got.EnvHash != firstHash {
		t.Fatalf("env after --cpus 8 and --no-container: %+v hash=%q want %q", got.Project.Env, got.EnvHash, firstHash)
	}
	op1.MustOp(t, "project", "set", name, "--rm-env-tool", "jq")
	if got = showEnv(); got.Project.Env == nil || got.Project.Env.Tools["jq"] != "" || got.Project.Env.Tools["go"] != "1.27.4" || got.EnvHash == firstHash {
		t.Fatalf("env after --rm-env-tool jq: %+v hash=%q", got.Project.Env, got.EnvHash)
	}
	envFile := filepath.Join(t.TempDir(), "env.json")
	if err := os.WriteFile(envFile, []byte(`{"cpus":2,"memory":"4g","base":{"linux":"ubuntu:24.04"},"tools":{"node":"22"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	op1.MustOp(t, "project", "set", name, "--env-file", envFile)
	if got = showEnv(); got.Project.Env == nil || got.Project.Env.CPUs != 2 || got.Project.Env.Memory != "4g" || got.Project.Env.Base.Linux != "ubuntu:24.04" || got.Project.Env.Tools["node"] != "22" || len(got.EnvHash) != 12 || got.EnvHash == firstHash {
		t.Fatalf("env after --env-file: %+v hash=%q", got.Project.Env, got.EnvHash)
	}
	op1.MustOp(t, "project", "set", name, "--env-file", "")
	if got = showEnv(); got.Project.Env != nil || got.EnvHash != "" {
		t.Fatalf("env after --env-file '': %+v hash=%q", got.Project.Env, got.EnvHash)
	}
}

// projectRecord returns the project's JSON record as a map.
func projectRecord(t *testing.T, n *fx.Node, name string) map[string]any {
	t.Helper()
	var doc struct {
		Project map[string]any `json:"project"`
	}
	n.MustOpJSON(t, &doc, "project", "show", name, "--json")
	return doc.Project
}

// workersField returns the workers value of the project's JSON record, or "" when the key is absent.
func workersField(t *testing.T, n *fx.Node, name string) string {
	t.Helper()
	v, ok := projectRecord(t, n, name)["workers"]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	if s == "" {
		t.Fatalf("workers key present but empty: %v", v)
	}
	return s
}
