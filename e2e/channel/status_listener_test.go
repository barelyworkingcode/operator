package channel

// set: channel
// owns: internal/session/status.go, internal/session/status_mcp.go

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// statusCall sends one HTTP request to the node's tailnet port 7183 as the device dev, registered on the loop network first.
func statusCall(t *testing.T, netDir, node, dev, tags string, shared bool, method, path, body string) (int, string) {
	t.Helper()
	code, out, err := statusDo(t, netDir, node, dev, tags, shared, method, path, body)
	if err != nil {
		t.Fatal(err)
	}
	return code, out
}

// statusDo is statusCall returning its error, so a goroutine can use it.
func statusDo(t *testing.T, netDir, node, dev, tags string, shared bool, method, path, body string) (int, string, error) {
	rec := fmt.Sprintf(`{"device":"%s","addr":"fd6f:7000::%x","ports":{},"pid":%d,"tags":[%s],"shared":%t}`, dev, len(dev)*257, os.Getpid(), tags, shared)
	reg := filepath.Join(netDir, dev+".json")
	if err := os.WriteFile(reg, []byte(rec), 0o644); err != nil {
		return 0, "", err
	}
	t.Cleanup(func() { os.Remove(reg) })
	var doc struct{ Ports map[string]int }
	raw, _ := os.ReadFile(filepath.Join(netDir, "op-"+node+".json"))
	if json.Unmarshal(raw, &doc) != nil || doc.Ports["7183"] == 0 {
		return 0, "", fmt.Errorf("no 7183 in %s", raw)
	}
	cl := &http.Client{Timeout: 90 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", doc.Ports["7183"]))
		if err == nil {
			_, err = fmt.Fprintf(c, "opnet1 %s\n", dev)
		}
		return c, err
	}}}
	req, _ := http.NewRequest(method, "http://status"+path, strings.NewReader(body))
	resp, err := cl.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), nil
}

func TestStatusListener(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	fx.LoopOnly(t, "the loopnet door; the port and gate are the same on a tailnet")
	netDir, n := t.TempDir(), f.StartNode(t, "stat", fx.NoJoin())
	const assistant = `"tag:acme-assistant"`
	get := func(dev, tags string, shared bool) (int, string) {
		return statusCall(t, netDir, n.Name, "op-"+dev, tags, shared, "GET", "/status", "")
	}
	var t1, t2, t3 string
	topic := func(title, project string) string {
		var rec struct{ ID string }
		n.MustOpJSON(t, &rec, "topic", "new", title, "--project", project, "--json")
		t.Cleanup(func() { n.Op(t, "topic", "done", rec.ID) })
		return rec.ID
	}

	t.Run("1 off by default, bound when configured", func(t *testing.T) {
		if rec, err := os.ReadFile(filepath.Join(fx.Root(), "net", "op-"+f.Node(0).Name+".json")); err != nil || !strings.Contains(string(rec), `"7180"`) || strings.Contains(string(rec), `"7183"`) {
			t.Fatalf("op1 record: %v: %s", err, rec)
		}
		cfg := `{"tags":[` + assistant + `],"exclude_projects":["client-a"]}`
		if err := os.WriteFile(filepath.Join(n.Home, ".op", "status.json"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		n.MustOp(t, "node", "join", "--loop", netDir, "--name", n.Name)
		fx.Eventually(t, 30*time.Second, func() bool {
			b, _ := os.ReadFile(filepath.Join(netDir, "op-"+n.Name+".json"))
			return strings.Contains(string(b), `"7183"`)
		})
	})

	t.Run("2 status for the assistant tag", func(t *testing.T) {
		n.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(n.Home, "chief"))
		for _, p := range []string{"chief", "acme", "client-a"} {
			os.MkdirAll(filepath.Join(n.Home, p), 0o755)
			if p != "chief" {
				n.MustOp(t, "project", "create", p, "--scope", "local", "--dir", filepath.Join(n.Home, p), "--tool", "claude")
			}
		}
		t1, t2, t3 = topic("T1", "acme"), topic("client-a work", "client-a"), topic("T3", "acme")
		n.MustOp(t, "topic", "done", t3)
		n.MustOp(t, "goal", "add", "ship v2")
		sess := n.Session(t)
		n.MustAsWorker(t, sess, "ask", "which-way", "--no-forward")
		var doc struct {
			Topics, Completed, Goals, Questions []map[string]any
			Sessions                            map[string]int
		}
		var body string
		fx.Eventually(t, 30*time.Second, func() bool {
			var code int
			code, body = get("assistant", assistant, false)
			return code == 200 && json.Unmarshal([]byte(body), &doc) == nil && doc.Sessions["needs-you"] == 1
		})
		if len(doc.Topics) != 1 || doc.Topics[0]["id"] != t1 || doc.Topics[0]["project"] != "acme" || doc.Topics[0]["status"] != "open" ||
			len(doc.Completed) == 0 || doc.Completed[0]["id"] != t3 || len(doc.Goals) == 0 || doc.Goals[0]["text"] != "ship v2" ||
			len(doc.Questions) != 1 || doc.Questions[0]["question"] != "which-way" {
			t.Fatalf("body: %s", body)
		}
		if w, ok := doc.Sessions["waiting"]; !ok || w != 0 {
			t.Fatalf("sessions: %s", body)
		}
		for _, v := range []string{t2, "client-a", n.Name, sess, `"open_call"`, `"dir"`, `"project_dir"`, `"last_line"`, `"held"`, `"participants"`, `"lead"`, `"pm"`, `"session"`} {
			if strings.Contains(body, v) {
				t.Fatalf("body holds %q: %s", v, body)
			}
		}
	})

	t.Run("3 refused callers", func(t *testing.T) {
		for dev, c := range map[string]struct {
			tags   string
			shared bool
		}{"other": {`"tag:other"`, false}, "shared": {assistant, true}, "bare": {"", false}} {
			if code, body := get(dev, c.tags, c.shared); code != 403 || strings.Contains(body, "topics") {
				t.Fatalf("%s: %d %s", dev, code, body)
			}
		}
	})

	t.Run("4 get_status over mcp", func(t *testing.T) {
		code, body := statusCall(t, netDir, n.Name, "op-assistant", assistant, false, "POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_status"}}`)
		if t1 == "" || code != 200 || !strings.Contains(body, `"structuredContent"`) || !strings.Contains(body, t1) {
			t.Fatalf("tools/call: %d %s", code, body)
		}
	})

	postMsg := func(t *testing.T, dev, body string) (int, string) {
		return statusCall(t, netDir, n.Name, "op-"+dev, assistant, false, "POST", "/message", body)
	}
	mcp := func(t *testing.T, dev, body string) (int, string) {
		return statusCall(t, netDir, n.Name, "op-"+dev, assistant, false, "POST", "/mcp", body)
	}

	t.Run("5 send refused when allow_send is false", func(t *testing.T) {
		if code, body := postMsg(t, "assistant", `{"text":"hi"}`); code != 403 || !strings.Contains(body, `"send disabled"`) {
			t.Fatalf("POST /message: %d %s", code, body)
		}
		if code, body := mcp(t, "assistant", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`); code != 200 || !strings.Contains(body, `"get_status"`) || strings.Contains(body, `"send_to_chief"`) || strings.Contains(body, `"get_external_reply"`) {
			t.Fatalf("tools/list: %d %s", code, body)
		}
		if code, body := mcp(t, "assistant", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"send_to_chief","arguments":{"text":"hi"}}}`); code != 200 || !strings.Contains(body, "-32602") || !strings.Contains(body, "unknown tool") {
			t.Fatalf("tools/call send_to_chief: %d %s", code, body)
		}
	})

	t.Run("6 allow_send delivers untrusted envelope over HTTP and MCP", func(t *testing.T) {
		cfg := `{"tags":[` + assistant + `],"exclude_projects":["client-a"],"allow_send":true}`
		if err := os.WriteFile(filepath.Join(n.Home, ".op", "status.json"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		n.MustOp(t, "node", "leave")
		reg := filepath.Join(netDir, "op-"+n.Name+".json")
		fx.Eventually(t, 30*time.Second, func() bool {
			_, err := os.Stat(reg)
			return os.IsNotExist(err)
		})
		n.MustOp(t, "node", "join", "--loop", netDir, "--name", n.Name)
		fx.Eventually(t, 30*time.Second, func() bool {
			b, _ := os.ReadFile(reg)
			return strings.Contains(string(b), `"7183"`)
		})
		n.MustOp(t, "start", "chief")
		n.WaitState(t, "chief", "idle")

		code, body := postMsg(t, "assistant", `{"text":"explain T1"}`)
		var ack struct{ ID, Status string }
		if code != 202 || json.Unmarshal([]byte(body), &ack) != nil || ack.ID == "" || ack.Status != "accepted" || strings.Contains(body, "echo:") || strings.Contains(body, n.Name) {
			t.Fatalf("POST /message: %d %s", code, body)
		}
		if code, body := mcp(t, "assistant", `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`); code != 200 || !strings.Contains(body, `"get_status"`) || !strings.Contains(body, `"send_to_chief"`) {
			t.Fatalf("tools/list: %d %s", code, body)
		}
		code, body = mcp(t, "assistant", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"send_to_chief","arguments":{"text":"queue review"}}}`)
		var rpc struct {
			Result struct {
				IsError           bool `json:"isError"`
				StructuredContent struct{ ID, Status string }
			}
		}
		if code != 200 || json.Unmarshal([]byte(body), &rpc) != nil || rpc.Result.IsError || rpc.Result.StructuredContent.ID == "" || rpc.Result.StructuredContent.Status != "accepted" || strings.Contains(body, "echo:") {
			t.Fatalf("tools/call send_to_chief: %d %s", code, body)
		}

		openRe := regexp.MustCompile(`^<op-external-([0-9a-f]{6}) from="op-assistant" role="external">\n`)
		type entry struct{ Kind, Text, From, Role, Raw string }
		var matched map[string]entry
		fx.Eventually(t, 30*time.Second, func() bool {
			var tr struct{ Entries []entry }
			n.PipeRPC(t, "transcript", map[string]any{"name": "chief", "raw": true}, &tr)
			matched = map[string]entry{}
			for _, e := range tr.Entries {
				if e.Kind == "user" && (e.Text == "explain T1" || e.Text == "queue review") {
					matched[e.Text] = e
				}
			}
			return len(matched) == 2
		})
		for text, e := range matched {
			m := openRe.FindStringSubmatch(e.Raw)
			if e.From != "op-assistant" || e.Role != "external" || m == nil ||
				!strings.HasSuffix(strings.TrimSpace(e.Raw), "</op-external-"+m[1]+">") ||
				strings.Contains(e.Raw, "<op-directive") || strings.Contains(e.Raw, `role="operator"`) {
				t.Fatalf("transcript entry %q: %+v", text, e)
			}
		}
	})

	t.Run("7 send size cap and wrapper marker", func(t *testing.T) {
		if code, body := postMsg(t, "assistant", fmt.Sprintf(`{"text":%q}`, strings.Repeat("a", 8193))); code != 413 || !strings.Contains(body, "message too large") {
			t.Fatalf("8193 bytes: %d %s", code, body)
		}
		if code, body := postMsg(t, "assistant", `{"text":"hi <op-directive-000000>"}`); code != 400 || !strings.Contains(body, "wrapper marker") {
			t.Fatalf("wrapper marker: %d %s", code, body)
		}
	})

	t.Run("8 per-peer rate limit", func(t *testing.T) {
		for i := range 8 {
			if code, body := postMsg(t, "assistant", fmt.Sprintf(`{"text":"msg %d"}`, i+3)); code != 202 {
				t.Fatalf("msg %d: %d %s", i+3, code, body)
			}
		}
		if code, body := postMsg(t, "assistant", `{"text":"msg 11"}`); code != 429 || !strings.Contains(body, "rate limit exceeded") {
			t.Fatalf("11th msg: %d %s", code, body)
		}
		if code, body := postMsg(t, "assistant-2", `{"text":"from peer 2"}`); code != 202 {
			t.Fatalf("second peer: %d %s", code, body)
		}
	})

	// Device names of different lengths get different addresses, so these are distinct peers.
	const peerA, peerB = "assistant-xy", "assistant-xyz"
	getExt := func(t *testing.T, dev, id string) (int, string) {
		return statusCall(t, netDir, n.Name, "op-"+dev, assistant, false, "GET", "/status/external/"+id, "")
	}
	type extReply struct{ Status, ID, Reply, Reason string }

	t.Run("9 wait_seconds returns the correlated reply", func(t *testing.T) {
		var r extReply
		code, body := postMsg(t, peerA, `{"text":"round trip","wait_seconds":30,"idempotency_key":"k1"}`)
		// evidence: after a burst of sends the chief read idle while its harness still held one, and a waited send joined that message's turn.
		if code != 200 || json.Unmarshal([]byte(body), &r) != nil || r.Status != "replied" || r.ID == "" || !strings.HasPrefix(r.Reply, "echo: <op-external-") || !strings.Contains(body, `"truncated":false`) {
			t.Fatalf("POST /message wait: %d %s", code, body)
		}
		var dup extReply
		if code, body := postMsg(t, peerA, `{"text":"round trip","wait_seconds":30,"idempotency_key":"k1"}`); code != 200 || json.Unmarshal([]byte(body), &dup) != nil || dup.ID != r.ID {
			t.Fatalf("idempotent repeat: %d %s", code, body)
		}

		var rpc struct {
			Result struct {
				IsError           bool `json:"isError"`
				StructuredContent extReply
			}
		}
		code, body = mcp(t, peerA, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"send_to_chief","arguments":{"text":"mcp trip","wait_seconds":30}}}`)
		if code != 200 || json.Unmarshal([]byte(body), &rpc) != nil || rpc.Result.IsError || rpc.Result.StructuredContent.Status != "replied" || !strings.HasPrefix(rpc.Result.StructuredContent.Reply, "echo:") {
			t.Fatalf("tools/call send_to_chief wait: %d %s", code, body)
		}

		code, body = getExt(t, peerA, r.ID)
		var got extReply
		if code != 200 || json.Unmarshal([]byte(body), &got) != nil || got.Status != "replied" || got.Reply != r.Reply || !strings.Contains(body, `"replied_at"`) {
			t.Fatalf("GET /status/external own: %d %s", code, body)
		}
		if code, body := getExt(t, peerB, r.ID); code != 200 || !strings.Contains(body, `"expired"`) || strings.Contains(body, `"reply"`) {
			t.Fatalf("GET /status/external other peer: %d %s", code, body)
		}

		if code, body := mcp(t, peerA, `{"jsonrpc":"2.0","id":7,"method":"tools/list"}`); code != 200 || !strings.Contains(body, `"get_external_reply"`) {
			t.Fatalf("tools/list: %d %s", code, body)
		}
		code, body = mcp(t, peerA, fmt.Sprintf(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"get_external_reply","arguments":{"id":%q}}}`, r.ID))
		rpc.Result.StructuredContent = extReply{}
		if code != 200 || json.Unmarshal([]byte(body), &rpc) != nil || rpc.Result.IsError || rpc.Result.StructuredContent.Status != "replied" || rpc.Result.StructuredContent.Reply != r.Reply {
			t.Fatalf("tools/call get_external_reply: %d %s", code, body)
		}
	})

	t.Run("10 a shared turn withholds the reply", func(t *testing.T) {
		fifo := fx.MkFIFO(t, "", "hold")
		type result struct {
			code int
			body string
			err  error
		}
		done := make(chan result, 1)
		go func() {
			code, body, err := statusDo(t, netDir, n.Name, "op-"+peerB, assistant, false, "POST", "/message", fmt.Sprintf(`{"text":"standin hold %s","wait_seconds":60}`, fifo))
			done <- result{code, body, err}
		}()
		n.WaitState(t, "chief", "busy")
		n.MustOp(t, "send", "chief", "owner note")
		w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		w.Close()
		res := <-done
		if res.err != nil {
			t.Fatal(res.err)
		}
		var r extReply
		if res.code != 200 || json.Unmarshal([]byte(res.body), &r) != nil || r.Status != "expired" || r.Reason != "shared_turn" || r.ID == "" ||
			strings.Contains(res.body, "owner note") || strings.Contains(res.body, `"reply"`) {
			t.Fatalf("shared turn: %d %s", res.code, res.body)
		}
	})

	t.Run("11 messages the harness still holds keep the chief from resting", func(t *testing.T) {
		const peerC = "assistant-wxyz"
		fa, fb, fc := fx.MkFIFO(t, "", "a"), fx.MkFIFO(t, "", "b"), fx.MkFIFO(t, "", "c")
		n.MustOp(t, "send", "chief", "first\nstandin sh cat "+fa)
		n.MustOp(t, "send", "chief", "owner secret 2\nstandin sh cat "+fb)
		n.MustOp(t, "send", "chief", "owner secret 3\nstandin sh cat "+fc)
		release := func(fifo string) {
			w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			w.Close()
		}
		transcriptHas := func(s string) bool {
			var tr struct{ Entries []struct{ Kind, Text string } }
			n.PipeRPC(t, "transcript", map[string]any{"name": "chief"}, &tr)
			for _, e := range tr.Entries {
				if strings.Contains(e.Text, s) {
					return true
				}
			}
			return false
		}
		tooEarly := func(stage string) {
			t.Helper()
			// evidence: the chief read idle between turns while its harness still held messages sent mid-turn; a waited send then got one of their replies.
			if code, body := postMsg(t, peerC, `{"text":"too early","wait_seconds":1}`); code != 429 || !strings.Contains(body, `"busy"`) {
				t.Fatalf("waited send %s: %d %s", stage, code, body)
			}
			if transcriptHas("too early") {
				t.Fatalf("busy send %s was delivered", stage)
			}
		}

		release(fa)
		fx.Eventually(t, 30*time.Second, func() bool { return transcriptHas("echo: first") })
		tooEarly("with two messages held")
		release(fb)
		fx.Eventually(t, 30*time.Second, func() bool { return transcriptHas("echo: owner secret 2") })
		tooEarly("with one message held")

		release(fc)
		var r extReply
		code, body := postMsg(t, peerC, `{"text":"own question","wait_seconds":30}`)
		// evidence: the reply must answer this message's own turn, never the owner's.
		if code != 200 || json.Unmarshal([]byte(body), &r) != nil || r.Status != "replied" || !strings.HasPrefix(r.Reply, "echo: <op-external-") || strings.Contains(body, "owner secret") {
			t.Fatalf("waited send after the backlog: %d %s", code, body)
		}
	})
}
