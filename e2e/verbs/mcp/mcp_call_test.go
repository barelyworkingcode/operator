package mcp

// verb: mcp call
// owns: internal/cli/mcp/mcp.go, internal/mcp/

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestMcpCallOK(t *testing.T) {
	// Serial: it registers an MCP, and the registry is one file per node.
	op1 := fx.Load(t).Node(0)
	m := fx.Name(t, "mcl")
	add(t, op1, m)
	const echo = `read_note {"title":"x"}`
	if r := op1.MustOp(t, "mcp", "call", m, "read_note", `{"title":"x"}`); !strings.Contains(r.Stdout, echo) {
		t.Fatalf("mcp call: stdout %q, want the tool's text %q", r.Stdout, echo)
	}
	var out struct {
		Node, MCP, Tool string
		Result          struct {
			Content []struct{ Type, Text string }
			IsError *bool
		}
	}
	op1.MustOpJSON(t, &out, "mcp", "call", m, "read_note", `{"title":"x"}`, "--json")
	if out.Node != "local" || out.MCP != m || out.Tool != "read_note" || out.Result.IsError == nil || *out.Result.IsError ||
		len(out.Result.Content) != 1 || out.Result.Content[0].Type != "text" || out.Result.Content[0].Text != echo {
		t.Fatalf("mcp call --json: %+v, want local %s read_note answering text %q, isError false", out, m, echo)
	}
	rec, err := os.ReadFile(filepath.Join(op1.Home, ".op", "mcp-record.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(string(rec), "\n") {
		if strings.Contains(l, `"mcp":"`+m+`"`) && strings.Contains(l, `"kind":"call"`) {
			lines = append(lines, l)
		}
	}
	if len(lines) != 2 {
		t.Fatalf("mcp-record.jsonl has %d call lines of %s, want one per call (2): %q", len(lines), m, lines)
	}
	for _, line := range lines {
		for _, want := range []string{`"tool":"read_note"`, `"outcome":"ok"`, `"who":"operator"`} {
			if !strings.Contains(line, want) {
				t.Fatalf("call line lacks %s: %q", want, line)
			}
		}
		if strings.Contains(line, `"project"`) || strings.Contains(line, "title") {
			t.Fatalf("the call line names a project or arguments: %s", line)
		}
	}
	if r := op1.AsWorker(t, op1.Session(t), "mcp", "call", m, "read_note"); r.Exit != 13 {
		t.Fatalf("a worker ran mcp call: exit %d, want 13", r.Exit)
	}
}
