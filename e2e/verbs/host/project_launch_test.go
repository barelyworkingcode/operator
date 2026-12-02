package host

// verb: project launch
// owns: internal/cli/projectrun/launch.go, internal/projecthost/spec.go

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

//go:embed testdata/TestProjectLaunchOK.golden
var testProjectLaunchOKGolden string

// plSecret stores a fake secret on op1 (the value goes in on stdin) and removes it when the test ends.
func plSecret(t *testing.T, n *fx.Node, name, value string) {
	t.Helper()
	if r := n.OpStdin(t, value+"\n", "secret", "add", name); r.Exit != 0 {
		t.Fatalf("secret add %s: exit %d: %s%s", name, r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "secret", "rm", name, "--yes") })
}

// plProject makes a persistent container project over a folder of its own, removes it and its host at the end, and returns the folder.
func plProject(t *testing.T, f *fx.Fixture, p, host string, secrets ...string) string {
	t.Helper()
	dir := t.TempDir()
	args := []string{"project", "create", p, "--scope", "local", "--dir", dir, "--tool", "claude", "--adapter", "claude", "--tool-path", "/work/standin",
		"--mode", "persistent", "--host", host, "--template", fx.Template(t)}
	for _, s := range secrets {
		args = append(args, "--secret", s)
	}
	n := f.Node(0)
	t.Cleanup(func() {
		n.Op(t, "container", "rm", host, "--destroy", "--yes")
		n.Op(t, "project", "rm", p)
	})
	if r := n.Op(t, args...); r.Exit != 0 {
		t.Fatalf("project create: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	return dir
}

func TestProjectLaunchOK(t *testing.T) {
	// Not parallel: the secret store and hosts.json are one file per node.
	f := fx.Load(t)
	n := f.Node(0)
	p, host := fx.Name(t, "plp"), f.HostName(t)
	key, value := fx.Name(t, "plk"), fx.Name(t, "optest-fake")
	plSecret(t, n, key, value)
	dir := plProject(t, f, p, host, key+"=env:PL_BOUND")

	// The launch stops at the dial of the container's node on the fake engine, so its exit is not asserted.
	r := n.Op(t, "project", "launch", p)
	if strings.Contains(r.Stdout+r.Stderr, value) {
		t.Fatal("a secret value appeared in op output")
	}
	// One bind mount, the folder at /work, and the project label: the golden create line.
	fx.Golden(t, testProjectLaunchOKGolden, fx.EngineCalls(t, host), map[string]string{host: "<host>", p: "<project>", dir: "<dir>", fx.Template(t): "<tmpl>", tzArg(): ""})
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
