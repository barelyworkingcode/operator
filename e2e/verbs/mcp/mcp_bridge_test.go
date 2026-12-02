package mcp

// verb: mcp bridge
// owns: internal/cli/mcp/bridge.go, internal/mcp/, internal/peernet/loopnet/loopnet.go

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

var credShape = regexp.MustCompile(`^opmcp_[0-9a-f]{64}$`)

// reply is one JSON-RPC line the bridge wrote.
type reply struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func TestMcpBridgeOK(t *testing.T) {
	// Serial: it registers an MCP and holds a credential on the node, and the registry is one file per node.
	op1 := fx.Load(t).Node(0)
	m, project := fx.Name(t, "mbr"), fx.Name(t, "mbrp")
	add(t, op1, m)
	if r := op1.Op(t, "project", "create", project, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude"); r.Exit != 0 {
		t.Fatalf("project create: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "project", "rm", project) })
	g := op1.Op(t, "project", "grant", "add", project, m, "--json")
	if g.Exit != 0 {
		t.Fatalf("project grant add: exit %d: %s", g.Exit, g.Stderr)
	}
	var doc struct {
		Credential string `json:"credential"`
	}
	g.JSON(t, &doc)
	if !credShape.MatchString(doc.Credential) {
		t.Fatal("the first grant minted no opmcp_ credential")
	}
	op1.HoldMCP(t, doc.Credential)

	// The caller's own _meta, context keys included, must never reach the MCP.
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read_note","arguments":{"title":"x"},"_meta":{"mail_accounts":["*"],"progressToken":7}}}`,
	}, "\n") + "\n"
	got := bridge(t, op1, in, m)
	var tools struct {
		Tools []struct{ Name string } `json:"tools"`
	}
	if err := json.Unmarshal(got[2].Result, &tools); err != nil || len(tools.Tools) != 3 {
		t.Fatalf("tools/list: %v: %d tools, want 3", err, len(tools.Tools))
	}
	if echo := callEcho(t, got[3]); strings.Contains(echo, "_meta") {
		t.Fatalf("a rule without context let _meta reach the MCP: %s", echo)
	}
	if r := op1.Op(t, "project", "grant", "add", project, m, "--tool", "read_note"); r.Exit != 0 {
		t.Fatalf("project grant add --tool: exit %d: %s", r.Exit, r.Stderr)
	}
	got = bridge(t, op1, in, m)
	if err := json.Unmarshal(got[2].Result, &tools); err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "read_note" {
		t.Fatalf("tools/list after --tool: %v: %+v, want [read_note]", err, tools.Tools)
	}

	sm := fx.Name(t, "mbrs")
	if r := op1.Op(t, "mcp", "add", sm, "--", fx.Bin("claude"), "mcp", "--context-schema"); r.Exit != 0 {
		t.Fatalf("mcp add --context-schema: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "mcp", "rm", sm) })
	fx.Eventually(t, 30*time.Second, func() bool { return list(t, op1)[sm].State == "ready" })
	if r := op1.Op(t, "project", "grant", "add", project, sm); r.Exit != 0 {
		t.Fatalf("project grant add scoped: exit %d: %s", r.Exit, r.Stderr)
	}
	got = bridge(t, op1, in, sm)
	if err := json.Unmarshal(got[2].Result, &tools); err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "fetch_page" {
		t.Fatalf("scoped tools/list without context: %v: %+v, want [fetch_page]", err, tools.Tools)
	}
	var denied struct {
		IsError bool                    `json:"isError"`
		Content []struct{ Text string } `json:"content"`
	}
	if err := json.Unmarshal(got[3].Result, &denied); err != nil || !denied.IsError || len(denied.Content) == 0 || !strings.Contains(denied.Content[0].Text, "mail_accounts") {
		t.Fatalf("scoped tools/call without context: %v %+v", err, denied)
	}

	marker := "optest-ctx-" + fx.Name(t, "c")
	if r := op1.Op(t, "project", "grant", "add", project, sm, "--read", "--context", "mail_accounts=Acme", "--context", "calendars=Acme*,"+marker); r.Exit != 0 {
		t.Fatalf("project grant add --context: exit %d: %s", r.Exit, r.Stderr)
	}
	echo := callEcho(t, bridge(t, op1, in, sm)[3])
	_, raw, _ := strings.Cut(echo, " _meta=")
	var meta map[string][]string
	want := map[string][]string{"calendars": {"Acme*", marker}, "mail_accounts": {"Acme"}}
	if err := json.Unmarshal([]byte(raw), &meta); err != nil || !reflect.DeepEqual(meta, want) {
		t.Fatalf("the MCP got _meta %q, want exactly the rule's context: %v", raw, err)
	}
	record, err := os.ReadFile(filepath.Join(op1.Home, ".op", "mcp-record.jsonl"))
	if err != nil || !strings.Contains(string(record), "calendars") || !strings.Contains(string(record), "mail_accounts") {
		t.Fatalf("mcp-record.jsonl names no context keys: %v", err)
	}
	var sawDenied bool
	for _, line := range strings.Split(strings.TrimSpace(string(record)), "\n") {
		var e struct{ MCP, Outcome, Reason string }
		if json.Unmarshal([]byte(line), &e) == nil && e.MCP == sm && e.Outcome == "denied" && strings.Contains(e.Reason, "mail_accounts") {
			sawDenied = true
		}
	}
	if !sawDenied {
		t.Fatalf("mcp-record.jsonl has no denied entry naming mail_accounts for %s", sm)
	}
	logs, _ := filepath.Glob(filepath.Join(op1.Home, ".op", "log", "op.jsonl*"))
	if len(logs) == 0 {
		t.Fatal("the node wrote no op.jsonl")
	}
	for _, f := range append(logs, filepath.Join(op1.Home, ".op", "mcp-record.jsonl")) {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), marker) {
			t.Fatalf("%s holds a context value", filepath.Base(f))
		}
	}
}

// bridge runs op mcp bridge with in on stdin and returns the replies by id; each must be a result.
func bridge(t *testing.T, n *fx.Node, in, m string) map[int]reply {
	t.Helper()
	r := n.OpStdin(t, in, "mcp", "bridge", m)
	if r.Exit != 0 {
		t.Fatalf("mcp bridge: exit %d: %s", r.Exit, r.Stderr)
	}
	got := map[int]reply{}
	for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
		var p reply
		if err := json.Unmarshal([]byte(line), &p); err != nil {
			t.Fatalf("a bridge line is not JSON: %v", err)
		}
		got[p.ID] = p
	}
	for id := 1; id <= strings.Count(in, "\n"); id++ {
		if p, ok := got[id]; !ok || len(p.Error) > 0 || len(p.Result) == 0 {
			t.Fatalf("reply %d: %+v", id, p)
		}
	}
	return got
}

// callEcho is the stand-in MCP's echo text of a tools/call reply.
func callEcho(t *testing.T, p reply) string {
	t.Helper()
	var call struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(p.Result, &call); err != nil || call.IsError || len(call.Content) == 0 {
		t.Fatalf("tools/call: %v isError=%v", err, call.IsError)
	}
	return call.Content[0].Text
}
