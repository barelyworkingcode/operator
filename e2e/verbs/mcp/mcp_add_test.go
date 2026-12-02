// Package mcp holds the verb tests of internal/cli/mcp (add, ls, rm, bridge).
package mcp

// verb: mcp add
// owns: internal/cli/mcp/mcp.go, internal/mcp/

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type status struct {
	Name  string            `json:"name"`
	State string            `json:"state"`
	Tools []json.RawMessage `json:"tools"`
	Error string            `json:"error"`
}

// list is op mcp ls --json on the node.
func list(t *testing.T, n *fx.Node) map[string]status {
	t.Helper()
	r := n.Op(t, "mcp", "ls", "--json")
	if r.Exit != 0 {
		t.Fatalf("mcp ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		MCPs []status `json:"mcps"`
	}
	r.JSON(t, &doc)
	m := map[string]status{}
	for _, s := range doc.MCPs {
		m[s.Name] = s
	}
	return m
}

// add registers the stand-in MCP under name, waits until it is ready and removes it when the test ends.
func add(t *testing.T, n *fx.Node, name string) {
	t.Helper()
	r := n.Op(t, "mcp", "add", name, "--", fx.Bin("claude"), "mcp")
	if r.Exit != 0 {
		t.Fatalf("mcp add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "mcp", "rm", name) })
	fx.Eventually(t, 30*time.Second, func() bool { return list(t, n)[name].State == "ready" })
}

func TestMcpAddOK(t *testing.T) {
	// Serial: the registry is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "madd")
	add(t, op1, name)
	if s := list(t, op1)[name]; s.State != "ready" || len(s.Tools) != 3 {
		t.Fatalf("mcp ls: %+v, want ready with 3 tools", s)
	}
	t.Run("chief", func(t *testing.T) {
		op1.WaitState(t, "chief", "idle")
		cname := fx.Name(t, "madc")
		p := op1.AsSessionStart(t, "chief", "mcp", "add", cname, "--", fx.Bin("claude"), "mcp")
		id := op1.WaitAsk(t, "chief", "op mcp add")
		t.Cleanup(func() { op1.Op(t, "mcp", "rm", cname) })
		if r := op1.Op(t, "owner", "approve", id); r.Exit != 0 {
			t.Fatalf("owner approve %s: exit %d: %s%s", id, r.Exit, r.Stdout, r.Stderr)
		}
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("the chief's mcp add after the owner's yes: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		fx.Eventually(t, 30*time.Second, func() bool { return list(t, op1)[cname].State == "ready" })
	})
	t.Run("http", func(t *testing.T) {
		canary, secret, demo := fx.Name(t, "http-canary"), fx.Name(t, "demo-key"), fx.Name(t, "demo")
		const note, session, version = "Note from the HTTP MCP", "s1", "2025-06-18"
		var deleted, bearerInitialized atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				deleted.CompareAndSwap(false, r.URL.Path == "/bearer" && r.Header.Get("Mcp-Session-Id") == session)
				return
			}
			var req map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.Method != http.MethodPost {
				t.Error("HTTP MCP did not receive a JSON-RPC POST")
				return
			}
			method, path := string(req["method"]), r.URL.Path
			bearer := map[string]string{"/bearer": "Bearer " + canary}[path]
			if path == "/bearer" && method == `"tools/call"` {
				bearer += "-rotated"
			}
			if r.Header.Get("Authorization") != bearer || r.Header.Get("X-API-Key") != map[string]string{"/custom": canary}[path] {
				t.Errorf("HTTP MCP %s %s received incorrect authentication headers", path, method)
			}
			if method != `"initialize"` && (r.Header.Get("Mcp-Session-Id") != session || r.Header.Get("MCP-Protocol-Version") != version) {
				t.Errorf("HTTP MCP %s %s received incorrect session or protocol headers", path, method)
			}
			w.Header().Set("Content-Type", "application/json")
			switch method {
			case `"initialize"`:
				w.Header().Set("Mcp-Session-Id", session)
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":%q,"capabilities":{"tools":{}},"serverInfo":{"name":"demo","version":"1"}}}`, req["id"], version)
			case `"notifications/initialized"`:
				bearerInitialized.CompareAndSwap(false, path == "/bearer")
				w.WriteHeader(http.StatusAccepted)
			case `"tools/list"`:
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"read_note","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}}`, req["id"])
			case `"tools/call"`:
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":%q}]}}\n\n", req["id"], note)
			}
		}))
		t.Cleanup(srv.Close)
		run := func(stdin string, args ...string) fx.Result {
			t.Helper()
			r := op1.OpStdin(t, stdin, args...)
			if strings.Contains(r.Stdout+r.Stderr, canary) || r.Exit != 0 {
				t.Fatalf("op %s exposed the HTTP MCP secret or failed (exit %d)", strings.Join(args, " "), r.Exit)
			}
			return r
		}
		run(canary+"\n", "secret", "add", secret)
		t.Cleanup(func() { op1.Op(t, "secret", "rm", secret) })
		for _, entry := range []struct {
			name, path, secretJSON, headerJSON string
			flags                              []string
		}{
			{demo, "/bearer", fmt.Sprintf("%q", secret), "", []string{"--secret", secret}},
			{fx.Name(t, "custom"), "/custom", fmt.Sprintf("%q", secret), `"X-API-Key"`, []string{"--secret", secret + "=header:X-API-Key"}},
			{fx.Name(t, "pub"), "/pub", "", "", nil},
		} {
			url := srv.URL + entry.path
			run("", append([]string{"mcp", "add", entry.name, "--url", url}, entry.flags...)...)
			t.Cleanup(func() { op1.Op(t, "mcp", "rm", entry.name) })
			fx.Eventually(t, 30*time.Second, func() bool {
				var doc struct{ MCPs []map[string]json.RawMessage }
				run("", "mcp", "ls", "--json").JSON(t, &doc)
				for _, row := range doc.MCPs {
					if string(row["name"]) == fmt.Sprintf("%q", entry.name) && string(row["state"]) == `"ready"` {
						if string(row["url"]) != fmt.Sprintf("%q", url) || row["command"] != nil || string(row["secret"]) != entry.secretJSON || string(row["secret_header"]) != entry.headerJSON ||
							(entry.name == demo && (!bearerInitialized.Load() || !strings.Contains(string(row["tools"]), `"read_note"`))) {
							t.Fatalf("mcp ls --json: incorrect HTTP registration or incomplete handshake for %s", entry.name)
						}
						return true
					}
				}
				return false
			})
		}
		if r := run("", "mcp", "ls"); !strings.Contains(r.Stdout, "secret "+secret) {
			t.Fatal("mcp ls did not show the bound secret name")
		}
		project := fx.Name(t, "http-project")
		run("", "project", "create", project, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude")
		t.Cleanup(func() { op1.Op(t, "project", "rm", project) })
		var grant struct{ Credential string }
		run("", "project", "grant", "add", project, demo, "--json").JSON(t, &grant)
		op1.HoldMCP(t, grant.Credential)
		run(canary+"-rotated\n", "secret", "add", secret, "--replace")
		in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read_note","arguments":{"title":"x"}}}` + "\n"
		replies := bridge(t, op1, in, demo)
		if callEcho(t, replies[2]) != note || strings.Contains(string(replies[1].Result)+string(replies[2].Result), canary) {
			t.Fatal("mcp bridge did not return the note from the SSE response or exposed the secret")
		}
		run("", "mcp", "rm", demo)
		if strings.Contains(run("", "mcp", "ls", "--json").Stdout, fmt.Sprintf("%q", demo)) || !deleted.Load() {
			t.Fatal("mcp rm did not remove the entry and send a DELETE with its session ID")
		}
		state := os.DirFS(filepath.Join(op1.Home, ".op"))
		rotatedLogs, _ := fs.Glob(state, "log/op.jsonl?*")
		for _, file := range append(rotatedLogs, "log/op.jsonl", "mcp.json", "mcp-record.jsonl", "mcp-grants.json", "node/err.log") {
			b, err := fs.ReadFile(state, file)
			if (err != nil && !(file == "node/err.log" && os.IsNotExist(err))) || strings.Contains(string(b), canary) ||
				(file == "mcp.json" && !strings.Contains(string(b), fmt.Sprintf("%q", secret))) {
				t.Fatalf("%s did not retain only the expected HTTP MCP secret metadata (read error: %v)", file, err)
			}
		}
	})
}
