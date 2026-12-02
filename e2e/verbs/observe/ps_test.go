// Package observe holds the verb tests of internal/cli/observe (ps, peek, watch).
package observe

// verb: ps
// owns: internal/cli/observe/session.go, internal/session/ps.go

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestPsOK(t *testing.T) {
	// Serial: it writes a configuration to the node's store, one file per node.
	f := fx.Load(t)
	op1, op2, op3 := f.Node(0), f.Node(1), f.Node(2)
	w := op2.Session(t)
	r := op1.Op(t, "ps", "--json")
	if r.Exit != 0 {
		t.Fatalf("ps: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Sessions []struct {
			Name   string          `json:"name"`
			Role   string          `json:"role"`
			Launch json.RawMessage `json:"launch"`
		} `json:"sessions"`
	}
	r.JSON(t, &doc)
	// Criteria 2, 6: a host session has no container key; so does a row of a node with no container block.
	noContainer := func(out string) {
		var raw struct {
			Sessions []map[string]json.RawMessage `json:"sessions"`
		}
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			t.Fatal(err)
		}
		for _, row := range raw.Sessions {
			if _, ok := row["container"]; ok {
				t.Fatalf("ps --json row carries container: %s", out)
			}
		}
	}
	noContainer(r.Stdout)
	chief := false
	for _, s := range doc.Sessions {
		chief = chief || s.Role == "chief"
		if s.Launch != nil {
			t.Fatalf("ps --json row %s carries launch: %s", s.Name, r.Stdout)
		}
	}
	if !chief {
		t.Fatalf("ps lists no chief: %s", r.Stdout)
	}
	r = op1.Op(t, "ps", op2.Name, "--json")
	if r.Exit != 0 {
		t.Fatalf("ps %s: exit %d: %s%s", op2.Name, r.Exit, r.Stdout, r.Stderr)
	}
	r.JSON(t, &doc)
	noContainer(r.Stdout)
	found := false
	for _, s := range doc.Sessions {
		found = found || s.Name == w
	}
	if !found {
		t.Fatalf("ps %s does not list %s: %s", op2.Name, w, r.Stdout)
	}
	// Criteria 5, 6: op3 is a container row of op1's hosts.json, so its rows name op1 as the node, in JSON and in the text column.
	hostsPath := filepath.Join(op1.Home, ".op", "hosts.json")
	orig, err := os.ReadFile(hostsPath)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var file struct {
		Hosts []map[string]any `json:"hosts"`
	}
	if len(orig) > 0 {
		if err := json.Unmarshal(orig, &file); err != nil {
			t.Fatal(err)
		}
	}
	file.Hosts = slices.DeleteFunc(file.Hosts, func(h map[string]any) bool { return h["name"] == op3.Name })
	file.Hosts = append(file.Hosts, map[string]any{
		"name": op3.Name, "kind": "container",
		"container": map[string]any{"template": "optest", "template_revision": "1", "image": "optest", "lifetime": "persistent", "mounts": []any{}},
	})
	rows, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if orig == nil {
			os.Remove(hostsPath)
		} else {
			os.WriteFile(hostsPath, orig, 0o600)
		}
	})
	if err := os.WriteFile(hostsPath, rows, 0o600); err != nil {
		t.Fatal(err)
	}
	w3 := op3.Session(t)
	r = op1.Op(t, "ps", op3.Name, "--json")
	if r.Exit != 0 {
		t.Fatalf("ps %s: exit %d: %s%s", op3.Name, r.Exit, r.Stdout, r.Stderr)
	}
	var cdoc struct {
		Sessions []struct {
			Name      string `json:"name"`
			Container *struct {
				Node string `json:"node"`
			} `json:"container"`
		} `json:"sessions"`
	}
	r.JSON(t, &cdoc)
	seen := false
	for _, s := range cdoc.Sessions {
		if s.Name != w3 {
			continue
		}
		seen = true
		if s.Container == nil || s.Container.Node != op1.Name {
			t.Fatalf("ps %s row %s: container.node is not %s: %s", op3.Name, w3, op1.Name, r.Stdout)
		}
	}
	if !seen {
		t.Fatalf("ps %s does not list %s: %s", op3.Name, w3, r.Stdout)
	}
	r = op1.Op(t, "ps", op3.Name)
	if r.Exit != 0 {
		t.Fatalf("ps %s: exit %d: %s%s", op3.Name, r.Exit, r.Stdout, r.Stderr)
	}
	textRow := false
	for _, line := range strings.Split(r.Stdout, "\n") {
		if f := strings.Fields(line); len(f) > 1 && strings.HasSuffix(f[0], "/"+w3) {
			textRow = true
			if f[1] != op1.Name {
				t.Fatalf("ps %s text: node column of %s is %q, not %s:\n%s", op3.Name, w3, f[1], op1.Name, r.Stdout)
			}
		}
	}
	if !textRow {
		t.Fatalf("ps %s text has no row for %s:\n%s", op3.Name, w3, r.Stdout)
	}
	// --launch --json adds launch to every row; a seeded API_KEY= argument is redacted in argv.
	tool := fx.Name(t, "tk")
	if r := op1.Op(t, "tool", "add", "local", tool, "--adapter", "pi", "--path", f.Standin, "--arg", "API_KEY=abc", "--arg", "Bearer tok123"); r.Exit != 0 {
		t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", tool) })
	if r := op1.Op(t, "tool", "config", "add", tool, "ubuntu"); r.Exit != 0 {
		t.Fatalf("config add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	w1 := fx.Name(t, "w")
	if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", w1, "--config", "ubuntu"); r.Exit != 0 {
		t.Fatalf("start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "kill", w1) })
	r = op1.Op(t, "ps", "local", "--launch", "--json")
	if r.Exit != 0 {
		t.Fatalf("ps --launch --json: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	// Criterion 1.8: the row names the configuration in --json and the tool column shows <tool> · <config>.
	if txt := op1.Op(t, "ps", "local"); txt.Exit != 0 || !strings.Contains(txt.Stdout, tool+" · ubuntu") {
		t.Fatalf("ps text has no %q: exit %d: %s", tool+" · ubuntu", txt.Exit, txt.Stdout)
	}
	var ldoc struct {
		Sessions []struct {
			Name   string `json:"name"`
			Tool   string `json:"tool"`
			Config string `json:"config"`
			Launch struct {
				Argv        []string `json:"argv"`
				PromptHead  string   `json:"prompt_head"`
				PromptBytes int      `json:"prompt_bytes"`
			} `json:"launch"`
		} `json:"sessions"`
	}
	r.JSON(t, &ldoc)
	redacted := false
	for _, s := range ldoc.Sessions {
		if len(s.Launch.Argv) == 0 {
			t.Fatalf("ps --launch --json row %s has no launch: %s", s.Name, r.Stdout)
		}
		if s.Name != w1 {
			continue
		}
		if s.Tool != tool || s.Config != "ubuntu" {
			t.Fatalf("ps --json row of %s: tool %q config %q, want %s ubuntu", w1, s.Tool, s.Config, tool)
		}
		for _, a := range s.Launch.Argv {
			if a == "API_KEY=abc" {
				t.Fatalf("ps --launch --json argv holds the seeded key: %s", r.Stdout)
			}
			if strings.Contains(a, "tok123") {
				t.Fatalf("ps --launch --json argv holds the Bearer token: %s", r.Stdout)
			}
			redacted = redacted || a == "API_KEY=[redacted]"
		}
	}
	if !redacted {
		t.Fatalf("ps --launch --json argv of %s has no redacted API_KEY: %s", w1, r.Stdout)
	}
}
