// Package tool holds the verb tests of internal/cli/tool (add, ls, rm).
package tool

// verb: tool add
// owns: internal/cli/tool/, internal/session/tools.go, internal/tools/

import (
	"encoding/json"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type record struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Adapter string `json:"adapter"`
	Builtin bool   `json:"builtin"`
}

func tools(t *testing.T, n *fx.Node) map[string]record {
	t.Helper()
	r := n.Op(t, "tool", "ls", "local", "--json")
	if r.Exit != 0 {
		t.Fatalf("tool ls: exit %d: %s", r.Exit, r.Stderr)
	}
	var doc struct {
		Tools []record `json:"tools"`
	}
	r.JSON(t, &doc)
	m := map[string]record{}
	for _, x := range doc.Tools {
		m[x.Name] = x
	}
	return m
}

func TestToolAddOK(t *testing.T) {
	// Serial: the store is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "tadd")
	// A free name needs --adapter (docs/CLI.md, op tool); the story's bare form exits 2.
	r := op1.Op(t, "tool", "add", "local", name, "--adapter", "claude", "--path", fx.Bin("claude"))
	if r.Exit != 0 {
		t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	got, ok := tools(t, op1)[name]
	if !ok || got.Path != fx.Bin("claude") {
		t.Fatalf("tool ls does not hold %s at the path: %+v", name, got)
	}
	toolAddAgy(t, op1)
}

type rpcTool struct {
	Name    string `json:"name"`
	Adapter string `json:"adapter"`
	Status  string `json:"status"`
}

func toolsRPC(t *testing.T, n *fx.Node) map[string]rpcTool {
	t.Helper()
	reqs := `{"id":"1","type":"request","method":"hello","params":{"proto":9,"min_proto":9,"op_version":"","commit":""}}` + "\n" +
		`{"id":"2","type":"request","method":"tools","params":{}}` + "\n"
	r := n.OpStdin(t, reqs, "node", "pipe")
	if r.Exit != 0 {
		t.Fatalf("node pipe tools: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
		var f struct {
			ID, Type string
			Result   struct{ Tools []rpcTool }
		}
		if json.Unmarshal([]byte(line), &f) == nil && f.ID == "2" {
			if f.Type != "response" {
				t.Fatalf("tools RPC: %s", line)
			}
			m := map[string]rpcTool{}
			for _, x := range f.Result.Tools {
				m[x.Name] = x
			}
			return m
		}
	}
	t.Fatalf("node pipe returned no tools response: %s", r.Stdout)
	return nil
}

// toolAddAgy covers built-in agy registration, tools RPC missing/installed status, and --adapter agy on a free name.
func toolAddAgy(t *testing.T, op1 *fx.Node) {
	t.Helper()
	standin := fx.Load(t).Standin
	if got, ok := toolsRPC(t, op1)["agy"]; !ok || got.Adapter != "agy-stream-json" || got.Status != "missing" {
		t.Fatalf("tools RPC before add: agy=%+v (ok=%v)", got, ok)
	}
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", "agy") })
	if r := op1.Op(t, "tool", "add", "local", "agy", "--path", standin); r.Exit != 0 {
		t.Fatalf("tool add local agy: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got, ok := tools(t, op1)["agy"]; !ok || got.Adapter != "agy-stream-json" || got.Path != standin {
		t.Fatalf("tool ls after add agy: %+v (ok=%v)", got, ok)
	}
	if got, ok := toolsRPC(t, op1)["agy"]; !ok || got.Adapter != "agy-stream-json" || got.Status != "installed" {
		t.Fatalf("tools RPC after add: agy=%+v (ok=%v)", got, ok)
	}
	free := fx.Name(t, "tagy")
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", free) })
	if r := op1.Op(t, "tool", "add", "local", free, "--adapter", "agy", "--path", standin); r.Exit != 0 {
		t.Fatalf("tool add %s --adapter agy: exit %d: %s%s", free, r.Exit, r.Stdout, r.Stderr)
	}
	if got, ok := tools(t, op1)[free]; !ok || got.Adapter != "agy-stream-json" || got.Path != standin {
		t.Fatalf("tool ls after add %s: %+v (ok=%v)", free, got, ok)
	}
	if r := op1.Op(t, "help", "tool", "add"); r.Exit != 0 || !strings.Contains(r.Stdout+r.Stderr, "agy") {
		t.Fatalf("help tool add does not mention agy: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}
