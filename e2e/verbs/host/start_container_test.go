package host

// verb: start
// owns: internal/session/worker_start.go, internal/session/topic_reap.go, internal/mesh/peer_sessions.go, internal/cli/host/host_retire.go, internal/projecthost/worker.go, internal/projecthost/slots.go, internal/projecthost/mirror.go, internal/cli/start/container.go, internal/cli/link/target.go, internal/projecthost/reconcile.go, internal/cli/project/project.go, internal/cli/vault/worker_secret.go, internal/cli/resume/resume.go, internal/cli/start/start.go, internal/session/topic_peer.go, internal/session/service.go, internal/session/project_start.go, internal/session/project_git.go

import (
	"bufio"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

var (
	//go:embed testdata/TestStartOK.golden
	testStartOKGolden string
	//go:embed testdata/TestWorkerStartDoorsContainer.golden
	testWorkerStartDoorsContainerGolden string
	//go:embed testdata/TestWorkerStartProjectTemplate.golden
	testWorkerStartProjectTemplateGolden string
	//go:embed testdata/TestWorkerStartNodeTemplate.golden
	testWorkerStartNodeTemplateGolden string
	//go:embed testdata/TestPeerContainerProjectStart.golden
	testPeerContainerProjectStartGolden string
	//go:embed testdata/TestPeerContainerProjectStartDedupesDeliveredSecret.golden
	testPeerContainerProjectStartDedupesDeliveredSecretGolden string
)

// containerWorkerNode keeps the seeded resource limits and replaces the image's tool recipe
// with a stand-in Claude that needs the network to install Git.
func containerWorkerNode(t *testing.T, f *fx.Fixture, mode string) *fx.Node {
	t.Helper()
	n := f.StartNode(t, "op4", fx.NoJoin())
	if mode == "" || mode == "container" {
		if r := n.Op(t, "node", "set", "local", "--isolation", "container"); r.Exit != 0 {
			t.Fatalf("node set local --isolation container: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	}
	standInWorkerTemplate(t, n)
	return n
}

// standInWorkerTemplate seeds the worker template of n and swaps in the stand-in tool recipe.
func standInWorkerTemplate(t *testing.T, n *fx.Node) { standInWorkerTemplateWith(t, n, workerClaude) }

// standInWorkerTemplateWith is standInWorkerTemplate with another stand-in recipe, a shell command that installs claude.
func standInWorkerTemplateWith(t *testing.T, n *fx.Node, check string) {
	t.Helper()
	if r := n.Op(t, "template", "show", "worker", "--json"); r.Exit != 0 {
		t.Fatalf("seed worker template: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	b, err := os.ReadFile(filepath.Join(n.Home, ".op", "templates", "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	// The image has no claude and the build has no source for one, and the clone needs git: an apt recipe whose
	// check writes a stand-in that reads its input and ends with it, so the tool probe finds the tool.
	doc["software"] = []string{"claude"}
	doc["aliases"] = map[string]any{"claude": map[string]any{
		"kind": "apt", "packages": []string{"git"},
		"check": check,
	}}
	b, _ = json.Marshal(doc)
	if err := os.WriteFile(filepath.Join(n.Home, ".op", "templates", "worker.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// workerClaude writes a stand-in claude that records the SHA-256 of each env variable it holds ("unset" when it holds
// none) in /tmp/digest-<VAR>, then reads its input and ends with it. The build probe runs it once and clears the files. A test reads the file to see what the worker holds.
const workerClaude = `printf '#!/bin/sh\nfor v in CLAUDE_CODE_OAUTH_TOKEN GH_TOKEN TS_DEV_KEY TS_DEV_CLIENT_ID CFG_PROBE; do\n` +
	`if [ -n "$(printenv $v)" ]; then printf %%s "$(printenv $v)" | sha256sum | head -c 64; else echo unset; fi > /tmp/digest-$v.tmp\n` +
	`mv /tmp/digest-$v.tmp /tmp/digest-$v\ndone\nexec cat\n' > /usr/local/bin/claude && chmod 755 /usr/local/bin/claude && claude </dev/null && rm -f /tmp/digest-*`

// workerKey is the project key of a folder no project is registered for: base name, then 6 hex of the folder's sha256.
func workerKey(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return regexp.MustCompile(`[^a-z0-9-]`).ReplaceAllString(strings.ToLower(filepath.Base(dir)), "") + "-" + hex.EncodeToString(sum[:])[:6]
}

// TestStartOK checks container starts up to the node dial and admission at the worker limit.
func TestStartOK(t *testing.T) {
	// Not parallel: op writes hosts.json with no lock, so two host adds at once lose one.
	f := fx.Load(t)
	n := containerWorkerNode(t, f, "")
	// A topic needs a chief folder: the worker's start joins its own topic, which the sweep reads.
	if r := n.Op(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(n.Home, "chief")); r.Exit != 0 {
		t.Fatalf("chief set: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	dir, _ := fx.GitRepo(t, true)
	key := workerKey(dir)
	if r := n.Op(t, "project", "create", key, "--scope", "local", "--dir", dir, "--tool", "claude"); r.Exit != 0 {
		t.Fatalf("project create %s: exit %d: %s%s", key, r.Exit, r.Stdout, r.Stderr)
	}
	workerCleanup(t, n, key)
	image := workerImage(t, n, "worker")
	if a := n.Op(t, "start", "local", "claude", "--dir", dir, "--name", "a"); !strings.Contains(a.Stderr, "building image op-worker:") {
		t.Fatalf("first start built no image: %s", a.Stderr)
	}
	if err := exec.Command("docker", "image", "inspect", image).Run(); err != nil {
		t.Fatalf("the start left no image %s: %v", image, err)
	}
	hostDir, _ := fx.GitRepo(t, true)
	hostProj := fx.Name(t, "spjh")
	if r := n.Op(t, "project", "create", hostProj, "--scope", "local", "--dir", hostDir, "--tool", "claude"); r.Exit != 0 {
		t.Fatalf("project create %s: exit %d: %s%s", hostProj, r.Exit, r.Stdout, r.Stderr)
	}
	workerCleanup(t, n, hostProj)
	if r := n.Op(t, "project", "set", hostProj, "--workers", "host"); r.Exit != 0 {
		t.Fatalf("project set --workers host: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	n.Op(t, "start", "local", "claude", "--dir", hostDir, "--project", hostProj, "--name", "h")
	tr := n.Op(t, "topic", "new", fx.Name(t, "tcr"), "--json")
	var topic struct {
		ID string `json:"id"`
	}
	tr.JSON(t, &topic)
	if tr.Exit != 0 || topic.ID == "" {
		t.Fatalf("topic new: exit %d: %s%s", tr.Exit, tr.Stdout, tr.Stderr)
	}
	n.Op(t, "start", "local", "claude", "--dir", dir, "--name", "t", "--topic", topic.ID)
	if out, err := exec.Command("docker", "create", "--name", key+"-1", "--label", "com.barelyworkingcode.op.project="+key, "--label", "com.barelyworkingcode.op.topic="+topic.ID, image, "/usr/local/bin/op", "node", "up", "--foreground").CombinedOutput(); err != nil {
		t.Fatalf("seed stopped topic container: %v: %s", err, out)
	}
	row := func(project, topic string) map[string]any {
		return map[string]any{"name": project + "-1", "kind": "container", "container": map[string]any{"template": "worker", "image": image, "lifetime": "persistent", "worker": true, "project": project, "topic": topic, "runtime": "docker"}}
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
	hostRow, _ := json.Marshal(map[string]any{"hosts": []any{row(key, topic.ID)}})
	writeRegistry(hostRow)
	realDocker, _ := exec.LookPath("docker")
	shim := t.TempDir()
	pipeShim := "#!/bin/sh\ncase \"$*\" in *\"op node pipe\"*) ;; *) exec '" + realDocker + "' \"$@\";; esac\nwhile IFS= read -r l; do\n" +
		"  id=$(printf '%s' \"$l\" | sed 's/.*\"id\":\"\\([^\"]*\\)\".*/\\1/')\n" +
		"  case \"$l\" in *'\"method\":\"hello\"'*) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{\"proto\":9,\"min_proto\":1,\"op_version\":\"v0.0.0\",\"commit\":\"0\",\"boot\":\"0f3a9c2e51b7d8a4\",\"os\":\"linux\",\"arch\":\"amd64\",\"path\":\"/usr/local/bin/op\",\"name\":\"\",\"caller\":{\"carrier\":\"pipe\",\"role\":\"operator\"}}}\\n' \"$id\";;\n" +
		"  *'\"method\":\"probe\"'*) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{\"tools\":[{\"name\":\"claude\",\"present\":true,\"path\":\"/usr/local/bin/claude\"}]}}\\n' \"$id\";;\n" +
		"  *'\"method\":\"start\"'*) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{\"name\":\"t2\",\"session_id\":\"s-t2\",\"state\":\"idle\",\"dir\":\"/work\"}}\\n' \"$id\"; break;;\n" +
		"  *) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{}}\\n' \"$id\";; esac\ndone\n"
	_ = os.WriteFile(filepath.Join(shim, "docker"), []byte(pipeShim), 0o755)
	startTopic := func() fx.Result {
		return n.OpEnv(t, []string{"PATH=" + shim + ":" + os.Getenv("PATH")}, "start", "local", "claude", "--dir", dir, "--name", "t2", "--topic", topic.ID)
	}
	reuseTopic := func() {
		t.Helper()
		if reuse := startTopic(); !strings.Contains(reuse.Stderr, "not on the tailnet") {
			t.Fatalf("reused topic container start skipped joinTailnet: exit %d stderr=%q", reuse.Exit, reuse.Stderr)
		}
	}
	reuseTopic()
	if r := n.Op(t, "node", "set", "max-workers", "1"); r.Exit != 0 {
		t.Fatalf("node set max-workers: exit %d: %s", r.Exit, r.Stderr)
	}
	if r := n.Op(t, "start", "local", "claude", "--dir", dir, "--name", "x"); r.Exit != 5 || !strings.Contains(r.Stderr, "op node ls") {
		t.Fatalf("fresh start at the worker limit: want exit 5 and the node ls hint, got %d: %s", r.Exit, r.Stderr)
	}
	reuseTopic()
	hostNode := f.StartNode(t, "op5", fx.NoJoin())
	if r := hostNode.Op(t, "node", "set", "max-workers", "1"); r.Exit != 0 {
		t.Fatalf("host node set max-workers: exit %d: %s", r.Exit, r.Stderr)
	}
	if err := os.WriteFile(filepath.Join(hostNode.Home, ".op", "hosts.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	startFrame, _ := json.Marshal(map[string]any{"dir": hostDir, "name": "registry-fault", "tool": map[string]string{"name": "shell"}})
	refusal := hostNode.OpStdin(t, `{"id":"1","type":"request","method":"hello","params":{"proto":9,"min_proto":9,"op_version":"","commit":""}}`+"\n"+
		`{"id":"2","type":"request","method":"start","params":`+string(startFrame)+"}\n", "node", "pipe")
	writeRegistry([]byte("{"))
	top := n.Op(t, "node", "top", "--json")
	rows, _ := json.Marshal(map[string]any{"hosts": []any{row(key, topic.ID), row(hostProj, "")}})
	writeRegistry(rows)
	var stats struct{ Slots json.RawMessage }
	top.JSON(t, &stats)
	if !strings.Contains(refusal.Stdout, `"type":"error"`) || top.Exit != 0 || (len(stats.Slots) != 0 && string(stats.Slots) != "null") {
		t.Errorf("malformed registry: want the start refused for the unreadable registry and top without slots; got start %q, top exit %d, slots %q", refusal.Stdout, top.Exit, stats.Slots)
	}
	for _, args := range [][]string{{"create", "--name", hostProj + "-1", image}, {"start", hostProj + "-1"}, {"stop", key + "-1"}} {
		if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("prepare worker containers with docker %s: %v: %s", args[0], err, out)
		}
	}
	if r := startTopic(); r.Exit != 5 {
		t.Errorf("stopped topic restart at capacity: exit %d, want 5: %s", r.Exit, r.Stderr)
	}
	fx.Golden(t, testStartOKGolden, fx.EngineCalls(t, n.Home, key, hostProj),
		map[string]string{n.Home: "<node>", n.Name: "<nodename>", key: "<key>", hostProj: "<hostproj>", dir: "<dir>", hostDir: "<hostdir>", topic.ID: "<topic>", tzArg(): ""})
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

// workerImage removes the image of the node's template tpl, so the next start builds it, and returns its name. The name
// is not run-prefixed, so another test's image would hide a missing build.
func workerImage(t *testing.T, n *fx.Node, tpl string) string {
	t.Helper()
	var d struct {
		Revision string `json:"revision"`
	}
	n.Op(t, "template", "show", tpl, "--json").JSON(t, &d)
	if d.Revision == "" {
		t.Fatalf("template show %s has no revision", tpl)
	}
	image := "op-" + tpl + ":" + d.Revision
	exec.Command("docker", "rmi", "-f", image).Run()
	return image
}

// TestStartWarnsStaleWorkerTemplate: a worker template seeded by an earlier release lacks built-in software.
// evidence: a container worker started with no gh after a node upgrade and nothing said why.
func TestStartWarnsStaleWorkerTemplate(t *testing.T) {
	// Not parallel: op writes hosts.json with no lock, so two host adds at once lose one.
	f := fx.Load(t)
	n := containerWorkerNode(t, f, "container")
	dir, _ := fx.GitRepo(t, true)
	key := workerKey(dir)
	workerCleanup(t, n, key)
	if r := n.Op(t, "project", "create", key, "--scope", "local", "--dir", dir, "--tool", "claude"); r.Exit != 0 {
		t.Fatalf("project create %s: exit %d: %s%s", key, r.Exit, r.Stdout, r.Stderr)
	}
	software := func() string {
		r := n.Op(t, "template", "show", "worker", "--json")
		var doc struct {
			Software []struct {
				Name string `json:"name"`
			} `json:"software"`
		}
		r.JSON(t, &doc)
		var names []string
		for _, s := range doc.Software {
			names = append(names, s.Name)
		}
		return strings.Join(names, ",")
	}
	before := software()
	if before != "claude" {
		t.Fatalf("worker template software %q before the start, want claude only", before)
	}
	// The start stops at the dial of the worker's node on the fake engine: its exit is not asserted.
	r := n.Op(t, "start", "local", "claude", "--dir", dir, "--name", "a")
	if !strings.Contains(r.Stderr, "worker template lacks built-in software: ") ||
		!strings.Contains(r.Stderr, "gh; run: op template add worker ") ||
		!strings.Contains(r.Stderr, ", then op template build worker") {
		t.Fatalf("start of a worker template with no gh printed no stale-template line on stderr: %s", r.Stderr)
	}
	if after := software(); after != before {
		t.Fatalf("start changed the worker template software from %q to %q", before, after)
	}
}

// Criteria 6, 10 and 11: with a runtime, op project launch of a project with no workers setting starts the worker in its own
// container, and the first start finds no image and builds it. The project's bound secret appears in no engine call and no
// output. The launch stops at the dial of the worker's node on the fake engine.
// evidence: op project launch on a node in the default mode refused with "this node runs workers in containers" instead of starting the worker.
func TestWorkerStartDoorsContainer(t *testing.T) {
	// Not parallel: op writes hosts.json with no lock, so two host adds at once lose one.
	f := fx.Load(t)
	n := containerWorkerNode(t, f, "")
	if r := n.Op(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(n.Home, "chief")); r.Exit != 0 {
		t.Fatalf("chief set: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	dir, _ := fx.GitRepo(t, true)
	key := workerKey(dir)
	secName, token := fx.Name(t, "wdc"), fx.Name(t, "optest-fake-wdc")
	if r := n.OpStdin(t, token+"\n", "secret", "add", secName); r.Exit != 0 {
		t.Fatalf("secret add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "secret", "rm", secName, "--yes") })
	if r := n.Op(t, "project", "create", key, "--scope", "local", "--dir", dir, "--tool", "claude", "--secret", secName+"=env:GH_TOKEN"); r.Exit != 0 {
		t.Fatalf("project create %s: exit %d: %s%s", key, r.Exit, r.Stdout, r.Stderr)
	}
	workerCleanup(t, n, key)
	image := workerImage(t, n, "worker")
	r := n.Op(t, "project", "launch", key, "--name", fx.Name(t, "wd"))
	if err := exec.Command("docker", "image", "inspect", image).Run(); err != nil {
		t.Fatalf("the launch left no image %s: %v", image, err)
	}
	calls, err := os.ReadFile(filepath.Join(fx.Root(), "engine", "calls.jsonl"))
	if err != nil || strings.Contains(string(calls)+r.Stdout+r.Stderr, token) {
		t.Fatalf("a secret value appeared in an engine call or op output (or the call log is unreadable: %v)", err)
	}
	fx.Golden(t, testWorkerStartDoorsContainerGolden, fx.EngineCalls(t, n.Home, key),
		map[string]string{n.Home: "<node>", key: "<key>", dir: "<dir>", tzArg(): ""})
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

// settingWorkerNode is containerWorkerNode with the given workers.json, and each of templates seeded as a copy of the stand-in worker template.
func settingWorkerNode(t *testing.T, f *fx.Fixture, setting string, templates ...string) *fx.Node {
	t.Helper()
	n := containerWorkerNode(t, f, "container")
	if err := os.WriteFile(filepath.Join(n.Home, ".op", "workers.json"), []byte(setting), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(n.Home, ".op", "templates", "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	for _, name := range templates {
		doc["name"] = name
		c, _ := json.Marshal(doc)
		if err := os.WriteFile(filepath.Join(n.Home, ".op", "templates", name+".json"), c, 0o600); err != nil {
			t.Fatal(err)
		}
		// The image name is not run-prefixed: start with none, and leave none.
		var tmpl struct {
			Revision string `json:"revision"`
		}
		n.Op(t, "template", "show", name, "--json").JSON(t, &tmpl)
		if tmpl.Revision == "" {
			t.Fatalf("template show %s has no revision", name)
		}
		image := "op-" + name + ":" + tmpl.Revision
		exec.Command("docker", "rmi", "-f", image).Run()
		t.Cleanup(func() { exec.Command("docker", "rmi", "-f", image).Run() })
	}
	return n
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

// evidence: container worker ran from a template with no Go toolchain and could not git commit.
func TestWorkerStartProjectTemplate(t *testing.T) {
	// Not parallel: op writes hosts.json with no lock, so two host adds at once lose one.
	f := fx.Load(t)
	projTpl, nodeTpl := fx.Name(t, "wtp"), fx.Name(t, "wtn")
	n := settingWorkerNode(t, f, `{"template":"`+nodeTpl+`"}`, projTpl, nodeTpl)
	dir, _ := fx.GitRepo(t, true)
	key := workerKey(dir)
	createWithWorkerTemplate(t, n, key, dir, projTpl)
	workerCleanup(t, n, key)
	r := n.Op(t, "start", "local", "claude", "--dir", dir, "--name", "a")
	if !strings.Contains(r.Stderr, "building image op-"+projTpl+":") || !strings.Contains(r.Stderr, "for template "+projTpl) {
		t.Fatalf("first start of template %s printed no build line for it: %s", projTpl, r.Stderr)
	}
	fx.Golden(t, testWorkerStartProjectTemplateGolden, fx.EngineCalls(t, n.Home, key),
		map[string]string{n.Home: "<node>", key: "<key>", dir: "<dir>", projTpl: "<projtpl>", nodeTpl: "<nodetpl>", tzArg(): ""})
}

// evidence: container worker ran from a template with no Go toolchain and could not git commit.
func TestWorkerStartNodeTemplate(t *testing.T) {
	// Not parallel: op writes hosts.json with no lock, so two host adds at once lose one.
	f := fx.Load(t)
	nodeTpl := fx.Name(t, "wtn")
	n := settingWorkerNode(t, f, `{"template":"`+nodeTpl+`"}`, nodeTpl)
	loose := t.TempDir()
	workerCleanup(t, n, "default")
	if loo := n.Op(t, "start", "local", "claude", "--dir", loose, "--name", "a"); !strings.Contains(loo.Stderr, "op project create") {
		t.Fatalf("start in an unmatched folder: stderr %q, want a note that names op project create", loo.Stderr)
	}
	pinned, _ := fx.GitRepo(t, true)
	pinnedKey := workerKey(pinned)
	createWithWorkerTemplate(t, n, pinnedKey, pinned, "worker")
	workerCleanup(t, n, pinnedKey)
	workerImage(t, n, "worker")
	n.Op(t, "start", "local", "claude", "--dir", pinned, "--name", "a")
	other, _ := fx.GitRepo(t, true)
	otherKey := workerKey(other)
	createWithWorkerTemplate(t, n, otherKey, other, nodeTpl)
	t.Cleanup(func() { n.Op(t, "project", "rm", otherKey) })
	n.Op(t, "start", "local", "claude", "--project", pinnedKey, "--dir", other, "--name", "b")
	fx.Golden(t, testWorkerStartNodeTemplateGolden, fx.EngineCalls(t, n.Home, "default-1", pinnedKey, otherKey),
		map[string]string{n.Home: "<node>", pinnedKey: "<pinned>", otherKey: "<other>", pinned: "<pinneddir>", other: "<otherdir>", loose: "<loose>", nodeTpl: "<nodetpl>", tzArg(): ""})
	r := n.Op(t, "node", "top", "--json")
	var d struct{ Workers string }
	r.JSON(t, &d)
	if r.Exit != 0 || d.Workers != "container" {
		t.Fatalf("node top: exit %d, workers %q, want container: %s%s", r.Exit, d.Workers, r.Stdout, r.Stderr)
	}
}

// createWithWorkerTemplate registers a project for dir and sets its worker template (project create has no such flag).
func createWithWorkerTemplate(t *testing.T, n *fx.Node, key, dir, tpl string) {
	t.Helper()
	if r := n.Op(t, "project", "create", key, "--scope", "local", "--dir", dir, "--tool", "claude"); r.Exit != 0 {
		t.Fatalf("project create %s: exit %d: %s%s", key, r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "project", "set", key, "--worker-template", tpl); r.Exit != 0 {
		t.Fatalf("project set %s --worker-template %s: exit %d: %s%s", key, tpl, r.Exit, r.Stdout, r.Stderr)
	}
}

// settingWorkerTemplates seeds each of names on n as a copy of the stand-in worker template, and removes its image on cleanup.
func settingWorkerTemplates(t *testing.T, n *fx.Node, names ...string) {
	t.Helper()
	standInWorkerTemplate(t, n)
	b, err := os.ReadFile(filepath.Join(n.Home, ".op", "templates", "worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		doc["name"] = name
		c, _ := json.Marshal(doc)
		if err := os.WriteFile(filepath.Join(n.Home, ".op", "templates", name+".json"), c, 0o600); err != nil {
			t.Fatal(err)
		}
		var tmpl struct {
			Revision string `json:"revision"`
		}
		n.Op(t, "template", "show", name, "--json").JSON(t, &tmpl)
		image := "op-" + name + ":" + tmpl.Revision
		t.Cleanup(func() { exec.Command("docker", "rmi", "-f", image).Run() })
	}
}

// evidence: a workers=container project started on a peer from the page ran in the peer's own folder with
// no secrets ("Not logged in"), because the relay's start frame carried neither the project's workers setting nor its bindings.
// The root holds a git-backed container project that binds GH_TOKEN; the peer runs in host mode and holds no project.
// No secret value appears in an engine call or in op's output.
func TestPeerContainerProjectStart(t *testing.T) {
	// Not parallel: op writes hosts.json with no lock, so two host adds at once lose one.
	f := fx.Load(t)
	fx.LoopOnly(t, "the peers meet on loopnet")
	hostGHToken := fx.Name(t, "optest-host-gh")
	net := fx.LoopNet(t.TempDir())
	peer := f.StartNode(t, "op4", net, fx.Env("GH_TOKEN", hostGHToken))
	standInWorkerTemplate(t, peer)
	if r := peer.Op(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(peer.Home, "chief")); r.Exit != 0 {
		t.Fatalf("chief set on the peer: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	hostSec, hostSecVal := fx.Name(t, "pcshs"), fx.Name(t, "optest-host-only")
	t.Cleanup(func() { peer.Op(t, "secret", "rm", hostSec, "--yes") })
	if r := peer.OpStdin(t, hostSecVal+"\n", "secret", "add", hostSec); r.Exit != 0 {
		t.Fatalf("peer secret add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := peer.Op(t, "container", "set", "local", "--secret", hostSec+"=env:HOST_ONLY_SECRET"); r.Exit != 0 {
		t.Fatalf("peer container set local --secret: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if err := os.MkdirAll(filepath.Join(peer.Home, ".config", "gh"), 0o700); err != nil {
		t.Fatal(err)
	}
	for p, body := range map[string]string{".gitconfig": "[user]\n\tname = host-only-git-marker\n", ".config/gh/hosts.yml": "github.com:\n  oauth_token: host-only-gh-marker\n"} {
		if err := os.WriteFile(filepath.Join(peer.Home, p), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	workerImage(t, peer, "worker")
	root := f.StartNode(t, "op4", net)
	proj := fx.Name(t, "pcs")
	secret, value := fx.Name(t, "pcss"), fx.Name(t, "optest-fake-pcs")
	if r := root.OpStdin(t, value+"\n", "secret", "add", secret); r.Exit != 0 {
		t.Fatalf("secret add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { root.Op(t, "secret", "rm", secret, "--yes") })
	if r := root.Op(t, "project", "create", proj, "--scope", "global", "--tool", "claude",
		"--git-url", "https://github.com/acme/app", "--git-branch", "main", "--secret", secret+"=env:GH_TOKEN"); r.Exit != 0 {
		t.Fatalf("project create %s: exit %d: %s%s", proj, r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { root.Op(t, "project", "rm", proj) })
	workerCleanup(t, peer, proj)
	if r := root.Op(t, "project", "set", proj, "--workers", "container"); r.Exit != 0 {
		t.Fatalf("project set --workers container: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	launch := root.Op(t, "project", "launch", peer.Name+"/"+proj, "--name", fx.Name(t, "pcsw"))
	tpl := fx.Name(t, "pcst")
	settingWorkerTemplates(t, root, tpl)
	if r := root.Op(t, "project", "set", proj, "--worker-template", tpl); r.Exit != 0 {
		t.Fatalf("project set --worker-template %s: exit %d: %s%s", tpl, r.Exit, r.Stdout, r.Stderr)
	}
	start := root.Op(t, "start", peer.Name, "claude", "--project", proj, "--name", fx.Name(t, "pcsx"))
	if r := peer.Op(t, "template", "show", tpl); r.Exit != 3 {
		t.Fatalf("peer template show %s: exit %d, want 3: the start must not save it on the peer: %s%s", tpl, r.Exit, r.Stdout, r.Stderr)
	}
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
	fx.Golden(t, testPeerContainerProjectStartGolden, fx.EngineCalls(t, peer.Home, proj),
		map[string]string{peer.Home: "<peer>", peer.Name: "<peername>", proj: "<proj>", tpl: "<tpl>", tzArg(): ""})
	root.Op(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(root.Home, "chief"))
	var topic struct{ ID string }
	root.Op(t, "topic", "new", fx.Name(t, "pcs2"), "--json").JSON(t, &topic)
	peer2 := f.StartNode(t, "op4", net)
	for _, host := range []string{peer.Name, peer2.Name} {
		want := proj + "-" + host + "-1"
		if r := root.Op(t, "start", host, "claude", "--project", proj, "--topic", topic.ID, "--name", fx.Name(t, "pcst")); !strings.Contains(r.Stderr, `host "`+want+`" started`) || !strings.Contains(r.Stderr, "(exit 126)") {
			t.Fatalf("start on %s did not reach fakeengine dial for %s: exit %d stderr=%q", host, want, r.Exit, r.Stderr)
		}
		if !slices.ContainsFunc(fx.EngineCalls(t, topic.ID), func(c fx.EngineCall) bool { return len(c.Args) > 2 && c.Args[0] == "create" && c.Args[2] == want }) {
			t.Fatalf("missing topic-labelled docker create --name %s", want)
		}
	}
}

// evidence: a container start refused every launch with
// "secrets X and X are both bound to variable Y": the peer also knew the project (same directory) and read its own
// copy of the binding, which landed in the same list as the root's delivered copy, twice. The refusal came before the
// worker's create, so a start that reaches the create and the dial of the worker's node is the fix.
func TestPeerContainerProjectStartDedupesDeliveredSecret(t *testing.T) {
	// Not parallel: op writes hosts.json with no lock, so two host adds at once lose one.
	f := fx.Load(t)
	fx.LoopOnly(t, "the peers meet on loopnet")
	net := fx.LoopNet(t.TempDir())
	peer := f.StartNode(t, "op4", net)
	standInWorkerTemplate(t, peer)
	if r := peer.Op(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(peer.Home, "chief")); r.Exit != 0 {
		t.Fatalf("chief set on the peer: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	workerImage(t, peer, "worker")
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
		if r := side.n.OpStdin(t, fx.Name(t, "optest-fake-pcd")+"\n", "secret", "add", secret); r.Exit != 0 {
			t.Fatalf("secret add on %s: exit %d: %s%s", side.n.Name, r.Exit, r.Stdout, r.Stderr)
		}
		args := append([]string{"project", "create", proj}, append(side.args, "--tool", "claude",
			"--git-url", "https://github.com/acme/app", "--git-branch", "main", "--secret", secret+"=env:GH_TOKEN")...)
		if r := side.n.Op(t, args...); r.Exit != 0 {
			t.Fatalf("project create %s on %s: exit %d: %s%s", proj, side.n.Name, r.Exit, r.Stdout, r.Stderr)
		}
		n := side.n
		t.Cleanup(func() {
			n.Op(t, "project", "rm", proj)
			n.Op(t, "secret", "rm", secret, "--yes")
		})
	}
	workerCleanup(t, peer, proj)
	if r := root.Op(t, "project", "set", proj, "--workers", "container"); r.Exit != 0 {
		t.Fatalf("project set --workers container: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := root.Op(t, "start", peer.Name, "claude", "--dir", t.TempDir(), "--project", proj, "--name", fx.Name(t, "pcdw")); strings.Contains(r.Stderr, "both bound") {
		t.Fatalf("start %s --project %s refused a doubled binding: %s", peer.Name, proj, r.Stderr)
	}
	fx.Golden(t, testPeerContainerProjectStartDedupesDeliveredSecretGolden, fx.EngineCalls(t, peer.Home, proj),
		map[string]string{peer.Home: "<peer>", peer.Name: "<peername>", proj: "<proj>", tzArg(): ""})
}
