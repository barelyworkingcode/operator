package tool

// verb: tool ls
// owns: internal/cli/tool/, internal/session/tools.go

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestToolLsOK(t *testing.T) {
	// Serial: it writes configurations to the node's store, one file per node.
	op1 := fx.Load(t).Node(0)
	if _, ok := tools(t, op1)["claude"]; !ok {
		t.Fatal("tool ls local does not list claude")
	}
	r := op1.Op(t, "tool", "ls", "local")
	if r.Exit != 0 || !strings.Contains(r.Stdout, "claude") {
		t.Fatalf("text tool ls: exit %d", r.Exit)
	}
	// Criterion 4.2: shell is listed as a built in terminal tool, in text and in JSON.
	if sh := tools(t, op1)["shell"]; sh.Adapter != "terminal" || !sh.Builtin {
		t.Fatalf("tool ls --json shell: %+v, want adapter terminal and builtin", sh)
	}
	if !regexp.MustCompile(`(?m)^shell\s+built in\s+terminal`).MatchString(r.Stdout) {
		t.Fatalf("text tool ls has no built in shell row: %s", r.Stdout)
	}
	cx := fx.Name(t, "tlscx")
	if r := op1.Op(t, "tool", "add", "local", cx, "--adapter", "codex", "--path", fx.Load(t).Standin); r.Exit != 0 {
		t.Fatalf("tool add codex: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", cx) })
	ag := fx.Name(t, "tlsag")
	if r := op1.Op(t, "tool", "add", "local", ag, "--adapter", "agy", "--path", fx.Load(t).Standin); r.Exit != 0 {
		t.Fatalf("tool add agy: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", ag) })
	var doc struct {
		Tools []map[string]json.RawMessage `json:"tools"`
	}
	lj := op1.Op(t, "tool", "ls", "local", "--json")
	lj.JSON(t, &doc)
	for _, x := range doc.Tools {
		var name string
		json.Unmarshal(x["name"], &name)
		switch name {
		case cx:
			var cr []struct {
				Name        string `json:"name"`
				Form        string `json:"form"`
				Refreshable bool   `json:"refreshable"`
			}
			json.Unmarshal(x["credentials"], &cr)
			if len(cr) != 1 || cr[0].Name != "codex-auth" || cr[0].Form != "file" || !cr[0].Refreshable {
				t.Fatalf("codex tool credentials: %+v, want codex-auth file refreshable", cr)
			}
		case ag:
			var cr []struct {
				Name        string `json:"name"`
				Form        string `json:"form"`
				Refreshable bool   `json:"refreshable"`
			}
			json.Unmarshal(x["credentials"], &cr)
			if len(cr) != 1 || cr[0].Name != "agy-oauth" || cr[0].Form != "file" || !cr[0].Refreshable {
				t.Fatalf("agy tool credentials: %+v, want agy-oauth file refreshable", cr)
			}
		case "shell":
			if _, has := x["credentials"]; has {
				t.Fatal("shell lists a credentials key")
			}
		}
	}
	// Criteria 1.2 and 1.6: a configuration shows (default) in the listing, and no host means local.
	pi := addPi(t, op1, "tls")
	addConfigs(t, op1, pi, "ubuntu", "anthropic")
	r = op1.Op(t, "tool", "ls", "local")
	if r.Exit != 0 || !strings.Contains(r.Stdout, "ubuntu (default)") || strings.Contains(r.Stdout, "anthropic (default)") {
		t.Fatalf("tool ls local: exit %d, no ubuntu (default): %s", r.Exit, r.Stdout)
	}
	if bare := op1.Op(t, "tool", "ls"); bare.Exit != 0 || bare.Stdout != r.Stdout {
		t.Fatalf("tool ls with no host: exit %d, differs from tool ls local:\n%s\n%s", bare.Exit, bare.Stdout, r.Stdout)
	}
}
