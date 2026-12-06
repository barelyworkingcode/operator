// Package tool holds the verb tests of internal/cli/tool (add, ls, rm).
package tool

// verb: tool add
// owns: internal/cli/tool/, internal/session/tools.go, internal/tools/

import (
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
	var doc struct {
		Tools []record `json:"tools"`
	}
	n.MustOpJSON(t, &doc, "tool", "ls", "local", "--json")
	m := map[string]record{}
	for _, x := range doc.Tools {
		m[x.Name] = x
	}
	return m
}

func TestToolAddOK(t *testing.T) {
	// Serial: modifies tools on the shared fixture node.
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "tadd")
	// A free name needs --adapter (docs/CLI.md, op tool); the story's bare form exits 2.
	op1.MustOp(t, "tool", "add", "local", name, "--adapter", "claude", "--path", fx.Bin("claude"))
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
	var res struct{ Tools []rpcTool }
	n.PipeRPC(t, "tools", nil, &res)
	m := map[string]rpcTool{}
	for _, x := range res.Tools {
		m[x.Name] = x
	}
	return m
}

// toolAddAgy covers built-in agy registration, tools RPC missing/installed status, and --adapter agy on a free name.
func toolAddAgy(t *testing.T, op1 *fx.Node) {
	t.Helper()
	standin := fx.Load(t).Standin
	if got, ok := toolsRPC(t, op1)["agy"]; !ok || got.Adapter != "agy-stream-json" || got.Status != "missing" {
		t.Fatalf("tools RPC before add: agy=%+v (ok=%v)", got, ok)
	}
	op1.AddTool(t, "local", "agy", "--path", standin)
	if got, ok := tools(t, op1)["agy"]; !ok || got.Adapter != "agy-stream-json" || got.Path != standin {
		t.Fatalf("tool ls after add agy: %+v (ok=%v)", got, ok)
	}
	if got, ok := toolsRPC(t, op1)["agy"]; !ok || got.Adapter != "agy-stream-json" || got.Status != "installed" {
		t.Fatalf("tools RPC after add: agy=%+v (ok=%v)", got, ok)
	}
	free := fx.Name(t, "tagy")
	op1.AddTool(t, "local", free, "--adapter", "agy", "--path", standin)
	if got, ok := tools(t, op1)[free]; !ok || got.Adapter != "agy-stream-json" || got.Path != standin {
		t.Fatalf("tool ls after add %s: %+v (ok=%v)", free, got, ok)
	}
	if r := op1.MustOp(t, "help", "tool", "add"); !strings.Contains(r.Stdout+r.Stderr, "agy") {
		t.Fatalf("help tool add does not mention agy: %s%s", r.Stdout, r.Stderr)
	}
}
