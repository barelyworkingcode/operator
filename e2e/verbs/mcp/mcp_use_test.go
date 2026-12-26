package mcp

// verb: mcp use
// owns: internal/cli/mcp/use.go, internal/mcp/

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestMcpUseOK(t *testing.T) {
	// Serial: it registers an MCP and a grant, and the registry is one file per node.
	op1 := fx.Load(t).Node(0)
	m, project := fx.Name(t, "mus"), fx.Name(t, "musp")
	add(t, op1, m)
	op1.MustOp(t, "project", "create", project, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude")
	t.Cleanup(func() { op1.Op(t, "project", "rm", project) })
	op1.MustOp(t, "project", "grant", "add", project, m, "--tool", "read_note")
	w := op1.Session(t, fx.Flags("--project", project))

	useGranted(t, op1, w, m)
}

// useGranted checks op mcp use as the worker: m lists and runs read_note, its one granted tool, and refuses write_note.
func useGranted(t *testing.T, n *fx.Node, worker, m string) {
	t.Helper()
	if r := n.MustAsWorker(t, worker, "mcp", "use", m); strings.TrimSpace(r.Stdout) != "read_note" {
		t.Fatalf("mcp use %s as the project's worker: stdout %q, want only read_note", m, r.Stdout)
	}
	const echo = `read_note {"title":"x"}`
	if r := n.MustAsWorker(t, worker, "mcp", "use", m, "read_note", `{"title":"x"}`); !strings.Contains(r.Stdout, echo) {
		t.Fatalf("mcp use %s read_note: stdout %q, want the tool's text %q", m, r.Stdout, echo)
	}
	if r := n.AsWorker(t, worker, "mcp", "use", m, "write_note", `{}`); r.Exit == 0 || !strings.Contains(r.Stderr, "denied: ") {
		t.Fatalf("mcp use write_note, which the grant does not allow: exit %d, want it denied: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

// A project's container worker uses the MCP tools the project is granted, through the node that made the container.
// The engine is fake: a shim answers the container's pipe during the launch, then a real container node takes the launched
// container's name, host key, device id and mcp.hold.
// evidence: op mcp use in a container worker answered "this node holds no credential for node1" for an MCP its project was granted.
// evidence: a container that was gone left its tailnet device behind, so the next one was named <name>-1 and refused its MCPs.
func TestMcpUseFromWorkerContainer(t *testing.T) {
	// Serial: t.Setenv gives every op call on the container node its host key.
	fx.LoopOnly(t, "the test writes a device id into the loop registry")
	f := fx.Load(t)
	netDir, pipeLog := t.TempDir(), filepath.Join(t.TempDir(), "pipe.log")
	shim := fx.PipeShim(t, "",
		fx.PipeLog(pipeLog),
		fx.PipeMethod("probe", `{"tools":[{"name":"claude","present":true,"path":"/usr/local/bin/claude"}]}`),
		fx.PipeMethod("mesh.join", `{"name":"w","device":"op-w","device_id":"device-1","joined":true}`),
		fx.PipeMethod("start", `{"name":"s1","session_id":"s-s1","state":"idle","dir":"/work"}`),
	)
	maker := f.StartNode(t, "mum", fx.LoopNet(netDir), fx.Env("PATH", shim+":"+os.Getenv("PATH")))
	var deleted atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v2/oauth/token":
			w.Write([]byte(`{"access_token":"standin-token"}`))
		case "POST /api/v2/tailnet/-/keys":
			w.Write([]byte(`{"key":"tskey-auth-standin"}`))
		case "DELETE /api/v2/device/device-1":
			deleted.Add(1)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.Close)
	editJSON(t, filepath.Join(maker.Home, ".op", "mesh.json"), func(m map[string]any) { m["api_url"] = api.URL })
	maker.MustOpStdin(t, "tskey-client-standin-secret\n", "secret", "add", "tailscale-oauth")
	m, project := fx.Name(t, "muc"), fx.Name(t, "mucp")
	add(t, maker, m)
	maker.MustOp(t, "project", "create", project, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude")
	maker.MustOp(t, "project", "set", project, "--workers", "container", "--mount")
	maker.MustOp(t, "project", "grant", "add", project, m, "--tool", "read_note")

	// The maker records the id its own node lists for the worker's device, so a live peer holds that name during the launches.
	worker := project + "-" + maker.Name + "-1"
	standin := f.StartNode(t, "mus", fx.NoJoin())
	standin.MustOp(t, "node", "join", "--loop", netDir, "--name", worker, "--tag", "tag:op-worker")
	editJSON(t, filepath.Join(netDir, "op-"+worker+".json"), func(dev map[string]any) { dev["id"] = "device-1" })
	fx.Eventually(t, 15*time.Second, func() bool {
		r := maker.Op(t, "node", "ls", "--json")
		return r.Exit == 0 && strings.Contains(r.Stdout, `"`+worker+`"`)
	})

	var first struct{ Host string }
	maker.MustOpJSON(t, &first, "project", "launch", project, "--json")
	if out, err := exec.Command("docker", "rm", "-f", first.Host).CombinedOutput(); err != nil {
		t.Fatalf("remove the container outside op: %v: %s", err, out)
	}
	maker.MustOp(t, "node", "jobs", "run", "sweep")
	launch := maker.MustOp(t, "project", "launch", project, "--json")
	if n := deleted.Load(); n != 1 {
		t.Fatalf("the relaunch deleted the gone container's device %d times, want once", n)
	}
	if !strings.Contains(launch.Stderr, "MCP access delivered: "+m) {
		t.Fatalf("launch stderr %q, want MCP access delivered: %s", launch.Stderr, m)
	}
	pipe, err := os.ReadFile(pipeLog)
	if err != nil || strings.Contains(string(pipe)+launch.Stdout+launch.Stderr, "opmcp_") {
		t.Fatalf("a credential reached the container's pipe or the launch's output (or the pipe log is unreadable: %v)", err)
	}
	// The launch's own frames name the container and carry its host key.
	var name, key, host, args string
	for _, line := range strings.Split(strings.TrimSpace(string(pipe)), "\n") {
		var fr struct {
			Method string
			Params struct {
				Name, Token, Host string
				Tool              struct{ Args []string }
			}
		}
		if err := json.Unmarshal([]byte(line), &fr); err != nil {
			t.Fatalf("pipe line %q: %v", line, err)
		}
		switch fr.Method {
		case "hello":
			key = fr.Params.Token
		case "mesh.join":
			name = fr.Params.Name
		case "mcp.hold":
			host = fr.Params.Host
		case "start":
			args = strings.Join(fr.Params.Tool.Args, " ")
		}
	}
	if host != maker.Name || !strings.Contains(args, "op-"+m) {
		t.Fatalf("mcp.hold names %q, want %s; start args %q, want op-%s", host, maker.Name, args, m)
	}

	standin.MustOp(t, "node", "down")
	sum := sha256.Sum256([]byte(key))
	t.Setenv("OP_TOKEN", key)
	w := f.StartNode(t, "muw", fx.NoJoin(), fx.Env("OP_CONTAINER", "1"), fx.Env("OP_HOST_KEY_SHA256", hex.EncodeToString(sum[:])))
	w.MustOp(t, "node", "join", "--loop", netDir, "--name", name, "--tag", "tag:op-worker")
	editJSON(t, filepath.Join(netDir, "op-"+name+".json"), func(dev map[string]any) { dev["id"] = "device-1" })
	fx.Eventually(t, 15*time.Second, func() bool {
		r := maker.OpEnv(t, []string{"OP_TOKEN="}, "node", "ls", "--json")
		return r.Exit == 0 && strings.Contains(r.Stdout, `"`+name+`"`)
	})
	w.MustOpStdin(t, `{"id":"1","type":"request","method":"hello","params":{"proto":9,"min_proto":9,"op_version":"","commit":"","token":"`+key+`"}}`+"\n"+
		`{"id":"2","type":"request","method":"mcp.hold","params":{"host":"`+host+`"}}`+"\n", "node", "pipe")
	useGranted(t, w, w.Session(t), m)
}

// editJSON rewrites the JSON object in file after edit has changed it.
func editJSON(t *testing.T, file string, edit func(map[string]any)) {
	t.Helper()
	var doc map[string]any
	b, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(b, &doc) != nil {
		t.Fatalf("read %s: %v: %s", file, err, b)
	}
	edit(doc)
	b, _ = json.Marshal(doc)
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
}
