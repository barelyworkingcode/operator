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
	r := op1.MustOp(t, "tool", "ls", "local")
	if !strings.Contains(r.Stdout, "claude") {
		t.Fatalf("text tool ls lacks claude: %s", r.Stdout)
	}
	// Criterion 4.2: shell is listed as a built in terminal tool, in text and in JSON.
	if sh := tools(t, op1)["shell"]; sh.Adapter != "terminal" || !sh.Builtin {
		t.Fatalf("tool ls --json shell: %+v, want adapter terminal and builtin", sh)
	}
	if !regexp.MustCompile(`(?m)^shell\s+built in\s+terminal`).MatchString(r.Stdout) {
		t.Fatalf("text tool ls has no built in shell row: %s", r.Stdout)
	}
	cx := fx.Name(t, "tlscx")
	op1.AddTool(t, "local", cx, "--adapter", "codex", "--path", fx.Load(t).Standin)
	ag := fx.Name(t, "tlsag")
	op1.AddTool(t, "local", ag, "--adapter", "agy", "--path", fx.Load(t).Standin)
	var doc struct {
		Tools []map[string]json.RawMessage `json:"tools"`
	}
	op1.MustOpJSON(t, &doc, "tool", "ls", "local", "--json")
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
	r = op1.MustOp(t, "tool", "ls", "local")
	if !strings.Contains(r.Stdout, "ubuntu (default)") || strings.Contains(r.Stdout, "anthropic (default)") {
		t.Fatalf("tool ls local: no ubuntu (default): %s", r.Stdout)
	}
	if bare := op1.MustOp(t, "tool", "ls"); bare.Stdout != r.Stdout {
		t.Fatalf("tool ls with no host differs from tool ls local:\n%s\n%s", bare.Stdout, r.Stdout)
	}
}
