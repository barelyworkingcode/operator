package host

// verb: project launch
// owns: internal/cli/projectrun/launch.go, internal/projecthost/spec.go

import (
	_ "embed"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

//go:embed testdata/TestProjectLaunchOK.golden
var testProjectLaunchOKGolden string

// plProject makes a persistent container project over a folder of its own, removes it and its host at the end, and returns the folder.
func plProject(t *testing.T, f *fx.Fixture, p, host string, secrets ...string) string {
	t.Helper()
	dir := t.TempDir()
	args := []string{"project", "create", p, "--scope", "local", "--dir", dir, "--tool", "claude", "--adapter", "claude", "--tool-path", "/work/standin",
		"--mode", "persistent", "--host", host}
	for _, s := range secrets {
		args = append(args, "--secret", s)
	}
	n := f.Node(0)
	t.Cleanup(func() {
		n.Op(t, "container", "rm", host, "--destroy", "--yes")
		n.Op(t, "project", "rm", p)
	})
	n.MustOp(t, args...)
	return dir
}

func TestProjectLaunchOK(t *testing.T) {
	// Not parallel: the secret store and hosts.json are one file per node.
	f := fx.Load(t)
	n := f.Node(0)
	p, host := fx.Name(t, "plp"), f.HostName(t)
	key, value := fx.Name(t, "plk"), fx.Name(t, "optest-fake")
	n.AddSecret(t, key, value)
	dir := plProject(t, f, p, host, key+"=env:PL_BOUND")

	// The launch stops at the dial of the container's node on the fake engine, so its exit is not asserted.
	r := n.Op(t, "project", "launch", p)
	if strings.Contains(r.Stdout+r.Stderr, value) {
		t.Fatal("a secret value appeared in op output")
	}
	// One bind mount, the folder at /work, and the project label: the golden create line.
	fx.Golden(t, testProjectLaunchOKGolden, fx.EngineCalls(t, host), map[string]string{host: "<host>", p: "<project>", dir: "<dir>", tzArg(): ""})
	// The launch rolls back its host when the dial fails, so a project's existing host is seeded: its row, and a container made
	// the way op makes it (same node id label). A relaunch after an image-affecting env change reuses it: no build, no create.
	var nodeLabel string
	for _, c := range fx.EngineCalls(t, host) {
		for _, a := range c.Args {
			if v, ok := strings.CutPrefix(a, "com.barelyworkingcode.op.node-id="); ok {
				nodeLabel = v
			}
		}
	}
	if nodeLabel == "" {
		t.Fatal("the first launch's create call carries no node id label")
	}
	var reg struct {
		Hosts []json.RawMessage `json:"hosts"`
	}
	hp := filepath.Join(n.Home, ".op", "hosts.json")
	b, err := os.ReadFile(hp)
	if err != nil || json.Unmarshal(b, &reg) != nil {
		t.Fatalf("read hosts.json: %v", err)
	}
	row, _ := json.Marshal(map[string]any{"name": host, "kind": "container", "container": map[string]any{
		"image": "op-worker:optest-driver", "lifetime": "persistent", "project": p, "runtime": "driver:docker",
		"mounts": []any{map[string]any{"source": dir, "target": "/work", "mode": "rw"}},
	}})
	b, _ = json.Marshal(map[string]any{"hosts": append(reg.Hosts, row)})
	if err := os.WriteFile(hp, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("docker", "create", "--name", host, "--label", "com.barelyworkingcode.op.driver=docker", "--label", "com.barelyworkingcode.op.node-id="+nodeLabel,
		"--label", "com.barelyworkingcode.op.project="+p, "op-worker:optest-driver", "/usr/local/bin/op", "node", "up", "--foreground").CombinedOutput(); err != nil {
		t.Fatalf("seed project host: %v: %s", err, out)
	}
	before := len(fx.EngineCalls(t, host, "op-env-"+p))
	n.MustOp(t, "project", "set", p, "--env-tool", "jq=latest")
	relaunch := n.Op(t, "project", "launch", p)
	for _, c := range fx.EngineCalls(t, host, "op-env-"+p)[before:] {
		if c.Args[0] == "build" || c.Args[0] == "create" {
			t.Fatalf("relaunch after an env change made engine call %v, want the existing host reused", c.Args[:3])
		}
	}
	// The launch reaches the existing container and stops at the dial of its node on the fake engine.
	if !strings.Contains(relaunch.Stderr, `host "`+host+`" started`) {
		t.Fatalf("relaunch did not start the existing host: exit %d: %s", relaunch.Exit, relaunch.Stderr)
	}
	logs, _ := filepath.Glob(filepath.Join(n.Home, ".op", "*.log"))
	logs = append(logs, filepath.Join(fx.Root(), "engine", "calls.jsonl"))
	for _, l := range logs {
		if b, err := os.ReadFile(l); err != nil || strings.Contains(string(b), value) {
			t.Fatalf("%s holds the value (or is unreadable: %v)", l, err)
		}
	}
}

// tzArg is the zone argument op adds to a create from the host's TZ or /etc/localtime. It differs per machine, so goldens
// leave it out.
func tzArg() string {
	z := strings.TrimPrefix(os.Getenv("TZ"), ":")
	if z == "" || z == "UTC" {
		p, _ := filepath.EvalSymlinks("/etc/localtime")
		_, z, _ = strings.Cut(p, "zoneinfo/")
	}
	if z == "" || z == "UTC" {
		return "\x00"
	}
	return " --env TZ=" + z
}
