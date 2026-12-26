package host

// verb: start
// owns: internal/session/worker_start.go, internal/session/topic_reap.go, internal/mesh/peer_sessions.go, internal/cli/host/host_retire.go, internal/projecthost/worker.go, internal/projecthost/slots.go, internal/projecthost/mirror.go, internal/cli/start/container.go, internal/cli/link/target.go, internal/projecthost/reconcile.go, internal/cli/project/project.go, internal/cli/vault/worker_secret.go, internal/cli/resume/resume.go, internal/cli/start/start.go, internal/session/topic_peer.go, internal/session/service.go, internal/session/project_start.go, internal/session/project_git.go

import (
	"bufio"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

var (
	//go:embed testdata/TestStartOK.golden
	testStartOKGolden string
	//go:embed testdata/TestWorkerStartDoorsContainer.golden
	testWorkerStartDoorsContainerGolden string
	//go:embed testdata/TestPeerContainerProjectStart.golden
	testPeerContainerProjectStartGolden string
	//go:embed testdata/TestPeerContainerProjectStartDedupesDeliveredSecret.golden
	testPeerContainerProjectStartDedupesDeliveredSecretGolden string
)

// containerWorkerNode keeps the seeded resource limits and replaces the image's tool recipe
// with a stand-in Claude that needs the network to install Git.
func containerWorkerNode(t *testing.T, f *fx.Fixture, mode string, opts ...fx.NodeOpt) *fx.Node {
	t.Helper()
	n := f.StartNode(t, "op4", append([]fx.NodeOpt{fx.NoJoin()}, opts...)...)
	if mode == "" || mode == "container" {
		n.MustOp(t, "node", "set", "local", "--isolation", "container")
	}
	return n
}

// workerKey is the project key of a folder no project is registered for: base name, then 6 hex of the folder's sha256.
func workerKey(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return regexp.MustCompile(`[^a-z0-9-]`).ReplaceAllString(strings.ToLower(filepath.Base(dir)), "") + "-" + hex.EncodeToString(sum[:])[:6]
}

// TestStartOK checks container starts up to the node dial and admission at the worker limit.
func TestStartOK(t *testing.T) {
	// Not parallel: modifies the shared node's hosts.json.
	f := fx.Load(t)
	n := containerWorkerNode(t, f, "")
	// A topic needs a chief folder: the worker's start joins its own topic, which the sweep reads.
	n.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(n.Home, "chief"))
	dir, _ := fx.GitRepo(t, true)
	key := workerKey(dir)
	n.MustOp(t, "project", "create", key, "--scope", "local", "--dir", dir, "--tool", "claude")
	workerCleanup(t, n, key)
	// The driver builds nothing: workers run the one image the node was given.
	const image = "op-worker:optest-driver"
	n.Op(t, "start", "local", "claude", "--dir", dir, "--name", "a")
	hostDir, _ := fx.GitRepo(t, true)
	hostProj := fx.Name(t, "spjh")
	n.MustOp(t, "project", "create", hostProj, "--scope", "local", "--dir", hostDir, "--tool", "claude")
	workerCleanup(t, n, hostProj)
	n.MustOp(t, "project", "set", hostProj, "--workers", "host")
	n.Op(t, "start", "local", "claude", "--dir", hostDir, "--project", hostProj, "--name", "h")
	topicID := n.NewTopic(t, fx.Name(t, "tcr"))
	n.Op(t, "start", "local", "claude", "--dir", dir, "--name", "t", "--topic", topicID)
	if out, err := exec.Command("docker", "create", "--name", key+"-1", "--label", "com.barelyworkingcode.op.driver=docker", "--label", "com.barelyworkingcode.op.node-id=seed", "--label", "com.barelyworkingcode.op.project="+key, "--label", "com.barelyworkingcode.op.topic="+topicID, image, "/usr/local/bin/op", "node", "up", "--foreground").CombinedOutput(); err != nil {
		t.Fatalf("seed stopped topic container: %v: %s", err, out)
	}
	row := func(project, topic string) map[string]any {
		return map[string]any{"name": project + "-1", "kind": "container", "container": map[string]any{"template": "worker", "image": image, "lifetime": "persistent", "worker": true, "project": project, "topic": topic, "runtime": "driver:docker"}}
	}
	// writeRegistry keeps the node's own row, which holds its isolation record and tools.
	var localRow json.RawMessage
	writeRegistry := func(data []byte) {
		t.Helper()
		var cur, next struct {
			Hosts []json.RawMessage `json:"hosts"`
		}
		old, _ := os.ReadFile(filepath.Join(n.Home, ".op", "hosts.json"))
		_ = json.Unmarshal(old, &cur)
		for _, h := range cur.Hosts {
			var k struct{ Kind string }
			if _ = json.Unmarshal(h, &k); k.Kind == "local" {
				localRow = h
			}
		}
		if json.Unmarshal(data, &next) == nil && localRow != nil {
			data, _ = json.Marshal(struct {
				Hosts []json.RawMessage `json:"hosts"`
			}{append([]json.RawMessage{localRow}, next.Hosts...)})
		}
		if err := os.WriteFile(filepath.Join(n.Home, ".op", "hosts.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hostRow, _ := json.Marshal(map[string]any{"hosts": []any{row(key, topicID)}})
	writeRegistry(hostRow)
	shim := fx.PipeShim(t, "",
		fx.PipeMethod("probe", `{"tools":[{"name":"claude","present":true,"path":"/usr/local/bin/claude"}]}`),
		fx.PipeMethod("ps", `{"sessions":[{"name":"w1","state":"idle"}]}`),
		fx.PipeCase(`*'"method":"start"'*) printf '{"id":"%s","type":"response","result":{"name":"t2","session_id":"s-t2","state":"idle","dir":"/work"}}\n' "$id"; break;;`),
	)
	startTopic := func() fx.Result {
		return n.OpEnv(t, []string{"PATH=" + shim + ":" + os.Getenv("PATH")}, "start", "local", "claude", "--dir", dir, "--name", "t2", "--topic", topicID)
	}
	reuseTopic := func() {
		t.Helper()
		if reuse := startTopic(); !strings.Contains(reuse.Stderr, "not on the tailnet") {
			t.Fatalf("reused topic container start skipped joinTailnet: exit %d stderr=%q", reuse.Exit, reuse.Stderr)
		}
	}
	reuseTopic()
	n.MustOp(t, "node", "set", "max-workers", "1")
	if r := n.Op(t, "start", "local", "claude", "--dir", dir, "--name", "x"); r.Exit != 5 || !strings.Contains(r.Stderr, "op node ls") {
		t.Fatalf("fresh start at the worker limit: want exit 5 and the node ls hint, got %d: %s", r.Exit, r.Stderr)
	}
	reuseTopic()
	hostNode := f.StartNode(t, "op5", fx.NoJoin())
	hostNode.MustOp(t, "node", "set", "max-workers", "1")
	if err := os.WriteFile(filepath.Join(hostNode.Home, ".op", "hosts.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	startFrame, _ := json.Marshal(map[string]any{"dir": hostDir, "name": "registry-fault", "tool": map[string]string{"name": "shell"}})
	refusal := hostNode.OpStdin(t, `{"id":"1","type":"request","method":"hello","params":{"proto":9,"min_proto":9,"op_version":"","commit":""}}`+"\n"+
		`{"id":"2","type":"request","method":"start","params":`+string(startFrame)+"}\n", "node", "pipe")
	writeRegistry([]byte("{"))
	top := n.Op(t, "node", "top", "--json")
	rows, _ := json.Marshal(map[string]any{"hosts": []any{row(key, topicID), row(hostProj, "")}})
	writeRegistry(rows)
	var stats struct{ Slots json.RawMessage }
	top.JSON(t, &stats)
	if !strings.Contains(refusal.Stdout, `"type":"error"`) || top.Exit != 0 || (len(stats.Slots) != 0 && string(stats.Slots) != "null") {
		t.Errorf("malformed registry: want the start refused for the unreadable registry and top without slots; got start %q, top exit %d, slots %q", refusal.Stdout, top.Exit, stats.Slots)
	}
	for _, args := range [][]string{{"create", "--name", hostProj + "-1", "--label", "com.barelyworkingcode.op.driver=docker", "--label", "com.barelyworkingcode.op.node-id=seed", "--label", "com.barelyworkingcode.op.project=" + hostProj, image}, {"start", hostProj + "-1"}, {"stop", key + "-1"}} {
		if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("prepare worker containers with docker %s: %v: %s", args[0], err, out)
		}
	}
	if r := startTopic(); r.Exit != 5 {
		t.Errorf("stopped topic restart at capacity: exit %d, want 5: %s", r.Exit, r.Stderr)
	}
	fx.Golden(t, testStartOKGolden, withoutEnvBuilds(t, fx.EngineCalls(t, n.Home, key, hostProj), 2),
		map[string]string{n.Home: "<node>", n.Name: "<nodename>", key: "<key>", hostProj: "<hostproj>", dir: "<dir>", hostDir: "<hostdir>", topicID: "<topic>", tzArg(): ""})
	var reg struct {
		Hosts []map[string]any `json:"hosts"`
	}
	hp := filepath.Join(n.Home, ".op", "hosts.json")
	b, _ := os.ReadFile(hp)
	_ = json.Unmarshal(b, &reg)
	for _, h := range reg.Hosts {
		delete(h, "isolation")
	}
	b, _ = json.Marshal(reg)
	_ = os.WriteFile(hp, b, 0o600)
	if r := n.Op(t, "start", "local", "claude", "--dir", dir, "--name", "norec"); r.Exit != 5 || !strings.Contains(r.Stderr, "no isolation record") {
		t.Fatalf("start with no isolation record: exit %d, want 5: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

// Criteria 6, 10 and 11: with a runtime, op project launch of a project with no workers setting starts the worker in its own
// container, and the first start finds no image and builds it. The project's bound secret appears in no engine call and no
// output. The launch stops at the dial of the worker's node on the fake engine.
// evidence: op project launch on a node in the default mode refused with "this node runs workers in containers" instead of starting the worker.
func TestWorkerStartDoorsContainer(t *testing.T) {
	// Not parallel: modifies the shared node's hosts.json.
	f := fx.Load(t)
	n := containerWorkerNode(t, f, "")
	n.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(n.Home, "chief"))
	dir, _ := fx.GitRepo(t, true)
	key := workerKey(dir)
	secName, token := fx.Name(t, "wdc"), fx.Name(t, "optest-fake-wdc")
	n.AddSecret(t, secName, token)
	n.MustOp(t, "project", "create", key, "--scope", "local", "--dir", dir, "--tool", "claude", "--secret", secName+"=env:GH_TOKEN")
	workerCleanup(t, n, key)
	r := n.Op(t, "project", "launch", key, "--name", fx.Name(t, "wd"))
	calls, err := os.ReadFile(filepath.Join(fx.Root(), "engine", "calls.jsonl"))
	if err != nil || strings.Contains(string(calls)+r.Stdout+r.Stderr, token) {
		t.Fatalf("a secret value appeared in an engine call or op output (or the call log is unreadable: %v)", err)
	}
	fx.Golden(t, testWorkerStartDoorsContainerGolden, withoutEnvBuilds(t, fx.EngineCalls(t, n.Home, key), 1),
		map[string]string{n.Home: "<node>", key: "<key>", dir: "<dir>", tzArg(): ""})
	if r := n.Op(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", "a"); !strings.Contains(r.Stderr, "op project create") {
		t.Fatalf("start in an unmatched folder: stderr %q, want a note that names op project create", r.Stderr)
	}
	var d struct{ Workers string }
	if tr := n.MustOpJSON(t, &d, "node", "top", "--json"); d.Workers != "container" {
		t.Fatalf("node top: workers %q, want container: %s", d.Workers, tr.Stdout)
	}
}

// A mounted project's worker gets the project's real folder at /work, and a folder that has become a symlink is refused.
// The start stops at the dial of the worker's node on the fake engine.
// evidence: the owner's local projects, some of them plain folders with no git, are to run in container workers on their real files.
func TestStartMountedProject(t *testing.T) {
	// Not parallel: modifies the shared node's hosts.json.
	n := containerWorkerNode(t, fx.Load(t), "")
	dir, moved, proj := t.TempDir(), filepath.Join(t.TempDir(), "moved"), fx.Name(t, "smp")
	n.MustOp(t, "project", "create", proj, "--scope", "local", "--dir", dir, "--tool", "claude")
	workerCleanup(t, n, proj)
	n.MustOp(t, "project", "set", proj, "--mount")
	creates := func() []fx.EngineCall {
		return slices.DeleteFunc(fx.EngineCalls(t, proj), func(c fx.EngineCall) bool { return c.Args[0] != "create" })
	}
	r := n.Op(t, "start", "local", "claude", "--project", proj)
	got := creates()
	if len(got) != 1 || strings.Count(strings.Join(got[0].Args, " "), "--mount ") != 1 || !slices.Contains(got[0].Args, "type=bind,source="+dir+",target=/work") {
		t.Fatalf("start: want one create whose only mount is %s at /work, got %q: exit %d: %s", dir, got, r.Exit, r.Stderr)
	}
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, dir); err != nil {
		t.Fatal(err)
	}
	r = n.Op(t, "start", "local", "claude", "--project", proj)
	if r.Exit != 2 || !strings.Contains(r.Stderr, moved) || len(creates()) != 1 {
		t.Fatalf("start with the folder a symlink: exit %d, creates %d, want exit 2 naming %s and no new create: %s", r.Exit, len(creates()), moved, r.Stderr)
	}

	// A kept worker that still mounts the folder can write its .git/config, so after --no-mount the start asks for a
	// refresh before it runs any git there. The fake engine keeps no worker, so the test writes its row.
	if err := errors.Join(os.Remove(dir), os.Rename(moved, dir)); err != nil {
		t.Fatal(err)
	}
	n.MustOp(t, "project", "set", proj, "--no-mount")
	var reg struct {
		Hosts []any `json:"hosts"`
	}
	hp, shim := filepath.Join(n.Home, ".op", "hosts.json"), t.TempDir()
	b, err := os.ReadFile(hp)
	if err != nil || json.Unmarshal(b, &reg) != nil {
		t.Fatalf("read hosts.json: %v: %s", err, b)
	}
	b, _ = json.Marshal(map[string]any{"hosts": append(reg.Hosts, map[string]any{"name": proj + "-1", "kind": "container", "container": map[string]any{
		"template": "worker", "image": "op-worker:optest-driver", "lifetime": "persistent", "worker": true, "project": proj, "runtime": "driver:docker",
		"mounts": []any{map[string]any{"source": dir, "target": "/work", "mode": "rw"}}}})})
	git := "#!/bin/sh\necho \"$@\" >> " + shim + "/calls\nexit 1\n"
	if err := errors.Join(os.WriteFile(hp, b, 0o600), os.WriteFile(filepath.Join(shim, "git"), []byte(git), 0o755)); err != nil {
		t.Fatal(err)
	}
	r = n.OpEnv(t, []string{"PATH=" + shim + ":" + os.Getenv("PATH")}, "start", "local", "claude", "--project", proj)
	if ran, _ := os.ReadFile(filepath.Join(shim, "calls")); r.Exit != 1 || !strings.Contains(r.Stderr, "--refresh") || len(ran) != 0 {
		t.Fatalf("start after --no-mount on a kept mounted worker: exit %d, host git %q, want exit 1 with --refresh and no git: %s", r.Exit, ran, r.Stderr)
	}
}

// TestStartReuseVerifiesDevice: op start reuses a worker container whose mesh.join reply names another registered device.
// The maker records the id its own node lists for the worker, and a second start of the now running worker mints and sends no key.
// evidence: op start wrote the device id that the container's own reply named, another device's, into the maker's hosts.json.
func TestStartReuseVerifiesDevice(t *testing.T) {
	fx.LoopOnly(t, "the test writes device ids into the loop registry")
	f := fx.Load(t)
	netDir := t.TempDir()
	n := f.StartNode(t, "op4", fx.LoopNet(netDir))
	n.MustOp(t, "node", "set", "local", "--isolation", "container")
	dir, _ := fx.GitRepo(t, true)
	proj := fx.Name(t, "srv")
	n.MustOp(t, "project", "create", proj, "--scope", "local", "--dir", dir, "--tool", "claude")
	workerCleanup(t, n, proj)
	worker := proj + "-1"
	state := filepath.Join(n.Home, ".op")
	readJSON := func(path string, dst any) {
		t.Helper()
		if b, err := os.ReadFile(path); err != nil || json.Unmarshal(b, dst) != nil {
			t.Fatalf("read %s: %v: %s", path, err, b)
		}
	}
	writeJSON := func(path string, v any) {
		t.Helper()
		b, err := json.Marshal(v)
		if err := errors.Join(err, os.WriteFile(path, b, 0o600)); err != nil {
			t.Fatal(err)
		}
	}

	// The worker's own node is live, so the maker lists it online. The victim is a second registered device.
	w := f.StartNode(t, "opw", fx.NoJoin(), fx.ContainerNode(t))
	w.MustOp(t, "node", "join", "--loop", netDir, "--name", worker, "--tag", "tag:op-worker")
	dev := map[string]any{}
	readJSON(filepath.Join(netDir, "op-"+worker+".json"), &dev)
	for device, id := range map[string]string{"op-" + worker: "device-1", "op-victim": "device-victim"} {
		dev["device"], dev["id"] = device, id
		writeJSON(filepath.Join(netDir, device+".json"), dev)
	}
	fx.Eventually(t, 15*time.Second, func() bool {
		r := n.Op(t, "node", "ls", "--json")
		return r.Exit == 0 && strings.Contains(r.Stdout, `"`+worker+`"`)
	})

	var minted atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v2/oauth/token":
			w.Write([]byte(`{"access_token":"standin-token"}`))
		case "POST /api/v2/tailnet/-/keys":
			minted.Add(1)
			w.Write([]byte(`{"id":"standin-key","key":"tskey-auth-standin"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.Close)
	mesh := map[string]any{}
	readJSON(filepath.Join(state, "mesh.json"), &mesh)
	mesh["api_url"] = api.URL
	writeJSON(filepath.Join(state, "mesh.json"), mesh)
	n.AddSecret(t, "tailscale-oauth", "tskey-client-standin-secret")

	const image = "op-worker:optest-driver"
	nodeID, err := os.ReadFile(filepath.Join(state, "authz", "node.id"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("docker", "create", "--name", worker, "--label", "com.barelyworkingcode.op.driver=docker", "--label", "com.barelyworkingcode.op.node-id="+strings.TrimSpace(string(nodeID)), "--label", "com.barelyworkingcode.op.project="+proj, image, "/usr/local/bin/op", "node", "up", "--foreground").CombinedOutput(); err != nil {
		t.Fatalf("create the stopped worker container: %v: %s", err, out)
	}
	hosts := filepath.Join(state, "hosts.json")
	var reg struct {
		Hosts []map[string]any `json:"hosts"`
	}
	readJSON(hosts, &reg)
	reg.Hosts = append(reg.Hosts, map[string]any{"name": worker, "kind": "container", "container": map[string]any{"template": "worker", "image": image, "lifetime": "persistent", "worker": true, "project": proj, "runtime": "driver:docker"}})
	writeJSON(hosts, reg)

	log := filepath.Join(t.TempDir(), "pipe.log")
	shim := fx.PipeShim(t, "", fx.PipeLog(log),
		fx.PipeMethod("probe", `{"tools":[{"name":"claude","present":true,"path":"/usr/local/bin/claude"}]}`),
		fx.PipeMethod("mesh.join", `{"name":"`+worker+`","device":"op-`+worker+`","device_id":"device-victim"}`),
		fx.PipeMethod("start", `{"name":"w","session_id":"s-w","state":"idle","dir":"/work"}`),
	)
	type row struct {
		Name      string
		Container struct {
			DeviceID string `json:"device_id"`
			PeerID   string `json:"peer_id"`
		}
	}
	keyedJoin := regexp.MustCompile(`"method":"mesh\.join".*"key"`)
	// The first start finds the container stopped and its row without ids; the second finds it running and recorded.
	for _, start := range []string{"first", "second"} {
		r := n.OpEnv(t, []string{"PATH=" + shim + ":" + os.Getenv("PATH")}, "start", "local", "claude", "--dir", dir, "--name", start)
		var got struct{ Hosts []row }
		readJSON(hosts, &got)
		i := slices.IndexFunc(got.Hosts, func(h row) bool { return h.Name == worker })
		if r.Exit != 0 || i < 0 || got.Hosts[i].Container.DeviceID != "device-1" || got.Hosts[i].Container.PeerID != "device-1" {
			t.Fatalf("%s start: exit %d, rows %+v, want %s with device_id and peer_id device-1: %s", start, r.Exit, got.Hosts, worker, r.Stderr)
		}
		frames, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		keyed := len(keyedJoin.FindAll(frames, -1))
		if minted.Load() != 1 || keyed != 1 {
			t.Fatalf("after the %s start: %d keys minted, %d mesh.join frames with a key, want 1 and 1 from the first start", start, minted.Load(), keyed)
		}
	}
}

// oldPeerProxy registers a loopnet name in front of the real node peer and forwards every connection to it, except that it
// answers hello under its own name and drops the container block from each start answer: the peer looks like one built before the start answer carried it.
func oldPeerProxy(t *testing.T, peer *fx.Node) string {
	t.Helper()
	regPath := filepath.Join(fx.Root(), "net", "op-"+peer.Name+".json")
	b, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	var reg map[string]any
	if err := json.Unmarshal(b, &reg); err != nil {
		t.Fatal(err)
	}
	ports, _ := reg["ports"].(map[string]any)
	real, _ := ports["7180"].(float64)
	if real == 0 {
		t.Fatalf("no 7180 in %s", b)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	name := "old-" + peer.Name
	ports["7180"] = ln.Addr().(*net.TCPAddr).Port
	reg["device"] = "op-" + name
	out, err := json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	proxyReg := filepath.Join(fx.Root(), "net", "op-"+name+".json")
	if err := os.WriteFile(proxyReg, out, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ln.Close()
		os.Remove(proxyReg)
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				cr := bufio.NewReader(c)
				first, err := cr.ReadBytes('\n')
				if err != nil {
					return
				}
				up, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(real))))
				if err != nil {
					return
				}
				defer up.Close()
				up.Write(first)
				go func() {
					for {
						l, err := cr.ReadBytes('\n')
						if len(l) > 0 {
							up.Write(l)
						}
						if err != nil {
							up.Close()
							return
						}
					}
				}()
				ur := bufio.NewReader(up)
				for {
					line, err := ur.ReadBytes('\n')
					if len(line) > 0 {
						var frame map[string]any
						if json.Unmarshal(line, &frame) == nil {
							if res, ok := frame["result"].(map[string]any); ok {
								_, has := res["container"]
								delete(res, "container")
								if _, named := res["name"]; named && res["op_version"] != nil {
									res["name"] = name
									has = true
								}
								if has {
									if nb, merr := json.Marshal(frame); merr == nil {
										line = append(nb, '\n')
									}
								}
							}
						}
						c.Write(line)
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	return name
}

// workerCleanup removes the worker host and cache volume of a folder's key, and the project of that name when there is one.
func workerCleanup(t *testing.T, n *fx.Node, key string) {
	t.Helper()
	t.Cleanup(func() {
		n.Op(t, "container", "rm", key+"-1", "--destroy", "--yes")
		n.Op(t, "container", "rm", key+"-"+n.Name+"-1", "--destroy", "--yes")
		n.Op(t, "project", "rm", key)
		exec.Command("docker", "volume", "rm", "-f", "op-cache-"+key).Run()
	})
}

// evidence: a workers=container project started on a peer from the page ran in the peer's own folder with
// no secrets ("Not logged in"), because the relay's start frame carried neither the project's workers setting nor its bindings.
// The root holds a git-backed container project that binds GH_TOKEN; the peer runs in host mode and holds no project.
// No secret value appears in an engine call or in op's output.
func TestPeerContainerProjectStart(t *testing.T) {
	// Not parallel: modifies the shared node's hosts.json.
	f := fx.Load(t)
	fx.LoopOnly(t, "the peers meet on loopnet")
	hostGHToken := fx.Name(t, "optest-host-gh")
	net := fx.LoopNet(t.TempDir())
	peer := f.StartNode(t, "op4", net, fx.Env("GH_TOKEN", hostGHToken))
	peer.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(peer.Home, "chief"))
	hostSec, hostSecVal := fx.Name(t, "pcshs"), fx.Name(t, "optest-host-only")
	peer.AddSecret(t, hostSec, hostSecVal)
	peer.MustOp(t, "container", "set", "local", "--secret", hostSec+"=env:HOST_ONLY_SECRET")
	if err := os.MkdirAll(filepath.Join(peer.Home, ".config", "gh"), 0o700); err != nil {
		t.Fatal(err)
	}
	for p, body := range map[string]string{".gitconfig": "[user]\n\tname = host-only-git-marker\n", ".config/gh/hosts.yml": "github.com:\n  oauth_token: host-only-gh-marker\n"} {
		if err := os.WriteFile(filepath.Join(peer.Home, p), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root := f.StartNode(t, "op4", net)
	proj := fx.Name(t, "pcs")
	secret, value := fx.Name(t, "pcss"), fx.Name(t, "optest-fake-pcs")
	root.AddSecret(t, secret, value)
	root.MustOp(t, "project", "create", proj, "--scope", "global", "--tool", "claude",
		"--git-url", "https://github.com/acme/app", "--git-branch", "main", "--secret", secret+"=env:GH_TOKEN")
	t.Cleanup(func() { root.Op(t, "project", "rm", proj) })
	workerCleanup(t, peer, proj)
	root.MustOp(t, "project", "set", proj, "--workers", "container")
	launch := root.Op(t, "project", "launch", peer.Name+"/"+proj, "--name", fx.Name(t, "pcsw"))
	start := root.Op(t, "start", peer.Name, "claude", "--project", proj, "--name", fx.Name(t, "pcsx"))
	if _, err := os.Stat(filepath.Join(peer.Home, "op", proj)); !os.IsNotExist(err) {
		t.Fatalf("contained --git-url start created a host checkout on peer: %v", err)
	}
	calls, err := os.ReadFile(filepath.Join(fx.Root(), "engine", "calls.jsonl"))
	if err != nil {
		t.Fatalf("engine call log unreadable: %v", err)
	}
	for _, forbidden := range []string{value, hostSecVal, hostGHToken, ".gitconfig", ".config/gh"} {
		if strings.Contains(string(calls)+launch.Stdout+launch.Stderr+start.Stdout+start.Stderr, forbidden) {
			t.Fatalf("forbidden marker %q appeared in engine calls or op output", forbidden)
		}
	}
	fx.Golden(t, testPeerContainerProjectStartGolden, withoutEnvBuilds(t, fx.EngineCalls(t, peer.Home, proj), 1),
		map[string]string{peer.Home: "<peer>", peer.Name: "<peername>", proj: "<proj>", tzArg(): ""})
	root.Op(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(root.Home, "chief"))
	tid := root.NewTopic(t, fx.Name(t, "pcs2"))
	peer2 := f.StartNode(t, "op4", net)
	for _, host := range []string{peer.Name, peer2.Name} {
		want := proj + "-" + host + "-1"
		if r := root.Op(t, "start", host, "claude", "--project", proj, "--topic", tid, "--name", fx.Name(t, "pcst")); !strings.Contains(r.Stderr, `host "`+want+`" started`) || !strings.Contains(r.Stderr, "(exit 126)") {
			t.Fatalf("start on %s did not reach fakeengine dial for %s: exit %d stderr=%q", host, want, r.Exit, r.Stderr)
		}
		if !slices.ContainsFunc(fx.EngineCalls(t, tid), func(c fx.EngineCall) bool { return len(c.Args) > 2 && c.Args[0] == "create" && c.Args[2] == want }) {
			t.Fatalf("missing topic-labelled docker create --name %s", want)
		}
	}
}

// evidence: a container start refused every launch with
// "secrets X and X are both bound to variable Y": the peer also knew the project (same directory) and read its own
// copy of the binding, which landed in the same list as the root's delivered copy, twice. The refusal came before the
// worker's create, so a start that reaches the create and the dial of the worker's node is the fix.
func TestPeerContainerProjectStartDedupesDeliveredSecret(t *testing.T) {
	// Not parallel: modifies the shared node's hosts.json.
	f := fx.Load(t)
	fx.LoopOnly(t, "the peers meet on loopnet")
	net := fx.LoopNet(t.TempDir())
	peer := f.StartNode(t, "op4", net)
	peer.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(peer.Home, "chief"))
	root := f.StartNode(t, "op4", net)
	proj := fx.Name(t, "pcd")
	secret := fx.Name(t, "pcds")
	// The root and the peer each register the project with their own value of one binding; the peer's directory is
	// where the managed checkout of this project name clones to on the peer.
	for _, side := range []struct {
		n    *fx.Node
		args []string
	}{
		{root, []string{"--scope", "global"}},
		{peer, []string{"--scope", "local", "--dir", filepath.Join(peer.Home, "op", proj)}},
	} {
		side.n.MustOpStdin(t, fx.Name(t, "optest-fake-pcd")+"\n", "secret", "add", secret)
		args := append([]string{"project", "create", proj}, append(side.args, "--tool", "claude",
			"--git-url", "https://github.com/acme/app", "--git-branch", "main", "--secret", secret+"=env:GH_TOKEN")...)
		side.n.MustOp(t, args...)
		n := side.n
		t.Cleanup(func() {
			n.Op(t, "project", "rm", proj)
			n.Op(t, "secret", "rm", secret, "--yes")
		})
	}
	workerCleanup(t, peer, proj)
	root.MustOp(t, "project", "set", proj, "--workers", "container")
	if r := root.Op(t, "start", peer.Name, "claude", "--dir", t.TempDir(), "--project", proj, "--name", fx.Name(t, "pcdw")); strings.Contains(r.Stderr, "both bound") {
		t.Fatalf("start %s --project %s refused a doubled binding: %s", peer.Name, proj, r.Stderr)
	}
	fx.Golden(t, testPeerContainerProjectStartDedupesDeliveredSecretGolden, withoutEnvBuilds(t, fx.EngineCalls(t, peer.Home, proj), 1),
		map[string]string{peer.Home: "<peer>", peer.Name: "<peername>", proj: "<proj>", tzArg(): ""})
}

// withoutEnvBuilds checks that the engine saw want `docker build` calls tagged op-env-<project>:<hash> (an unmatched or
// env-less start builds the default env first, in a temp folder whose name varies) and returns the other calls.
func withoutEnvBuilds(t *testing.T, calls []fx.EngineCall, want int) []fx.EngineCall {
	t.Helper()
	var rest []fx.EngineCall
	builds := 0
	for _, c := range calls {
		if len(c.Args) > 0 && c.Args[0] == "build" && slices.ContainsFunc(c.Args, func(a string) bool { return strings.HasPrefix(a, "op-env-") }) {
			builds++
			continue
		}
		rest = append(rest, c)
	}
	if builds != want {
		t.Errorf("engine saw %d op-env builds, want %d", builds, want)
	}
	return rest
}
