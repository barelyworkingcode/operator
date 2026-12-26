package driver

// verb: start
// owns: drivers/docker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// evidence: docs/CLI.md describes standalone driver:docker workers backed by a local Docker image.
func TestDockerDriverLifecycleOK(t *testing.T) {
	t.Parallel()
	fakeDocker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatalf("look up fake docker: %v", err)
	}
	tmp := t.TempDir()
	root, state, pipeArgv, cfCopy := filepath.Join(tmp, "root"), filepath.Join(tmp, "state"), filepath.Join(tmp, "pipe.argv"), filepath.Join(tmp, "Containerfile")
	wrapper := "#!/bin/sh\nset -eu\ncase \"${1-} $*\" in \"exec \"*\" /usr/local/bin/op node pipe \"*) printf '%s\\n' \"$@\" >\"$PIPE_ARGV\"; exec cat;; \"build build --file \"*) cp \"$3\" \"$CF_COPY\";; \"volume volume inspect \"*denied-work) echo 'permission denied' >&2; exit 1;; esac\nexec \"$FAKE_DOCKER\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(tmp, "docker"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "PATH="+tmp+string(os.PathListSeparator)+os.Getenv("PATH"),
		"OPTEST_ROOT="+root, "OP_STATE_DIR="+state, "OP_DOCKER_IMAGE=op-worker:pilot",
		"FAKE_DOCKER="+fakeDocker, "PIPE_ARGV="+pipeArgv, "CF_COPY="+cfCopy)
	run := func(stdin, exe string, args ...string) string {
		t.Helper()
		c := exec.Command(exe, args...)
		c.Env, c.Stdin = env, strings.NewReader(stdin)
		var out, errb bytes.Buffer
		c.Stdout, c.Stderr = &out, &errb
		if err := c.Run(); err != nil {
			t.Fatalf("%s %v: %v: %s%s", filepath.Base(exe), args, err, out.String(), errb.String())
		}
		return out.String()
	}
	const driver = "../../../drivers/docker"
	runJSON := func(stdin string, dst any, args ...string) {
		t.Helper()
		if out := run(stdin, driver, args...); json.Unmarshal([]byte(out), dst) != nil {
			t.Fatalf("decode %v: %s", args, out)
		}
	}
	creates := func() (out [][]string) {
		b, err := os.ReadFile(filepath.Join(root, "engine", "calls.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		for _, ln := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var c fx.EngineCall
			if json.Unmarshal([]byte(ln), &c) == nil && len(c.Args) > 0 && c.Args[0] == "create" {
				out = append(out, c.Args)
			}
		}
		return out
	}
	run("", fakeDocker, "build", "-t", "op-worker:pilot", ".")

	var info struct {
		APIVersion      int `json:"api_version"`
		Isolation, Arch string
		Build           bool
	}
	runJSON(`{"api_version":1}`, &info, "info")
	if info.APIVersion != 1 || info.Isolation != "shared-kernel" || info.Arch != runtime.GOARCH || !info.Build {
		t.Fatalf("info: got %+v, want v1 shared-kernel %s build=true", info, runtime.GOARCH)
	}
	name, mirror := fx.Name(t, "acme"), t.TempDir()
	upReq := fmt.Sprintf(`{"api_version":1,"name":%q,"image":"driver:docker","template":"worker","cpus":4,"memory":"2g","mounts":[{"source":%q,"target":"/mirror","readonly":true,"volume":false}],"labels":{"com.barelyworkingcode.op.node-id":"node-a","com.barelyworkingcode.op.project":"acme"},"host_key_sha256":"aaaaaaaaaaaaaaaa","tz":"UTC","net":""}`, name, mirror)
	type ctrRes struct {
		Name, State, Image string
		CPUs               int               `json:"cpus"`
		MemoryBytes        int64             `json:"memory_bytes"`
		Labels             map[string]string `json:"labels"`
		FinishedAt         string            `json:"finished_at"`
		Destroyed          bool              `json:"destroyed"`
	}
	var res ctrRes
	runJSON(upReq, &res, "up")
	if res.Name != name || res.State != "running" {
		t.Fatalf("fresh up: got %+v", res)
	}
	id := strings.TrimSpace(run("", fakeDocker, "inspect", "--format", "{{.Id}}", name))
	cc := creates()
	if len(cc) != 1 {
		t.Fatalf("create calls: got %d, want 1", len(cc))
	}
	for _, want := range []string{"--init", "ALL", "no-new-privileges", "2048", "never", "com.barelyworkingcode.op.driver=docker", mirror, "/mirror", "readonly"} {
		if !strings.Contains(strings.Join(cc[0], " "), want) {
			t.Fatalf("create call missing %q: %v", want, cc[0])
		}
	}
	req := fmt.Sprintf(`{"api_version":1,"name":%q}`, name)
	runJSON(req, &res, "status")
	if res.Name != name || res.State != "running" || res.Image != "op-worker:pilot" || res.CPUs != 4 || res.MemoryBytes != 2147483648 || res.Labels["com.barelyworkingcode.op.project"] != "acme" {
		t.Fatalf("status: got %+v", res)
	}
	runJSON(req, &res, "stop")
	if res.State != "stopped" {
		t.Fatalf("stop: got %+v", res)
	}
	var listed []ctrRes
	runJSON(`{"api_version":1,"label":"com.barelyworkingcode.op.project"}`, &listed, "list")
	if len(listed) != 1 || listed[0].Name != name || listed[0].State != "exited" {
		t.Fatalf("list after stop: got %+v", listed)
	}
	if _, err := time.Parse(time.RFC3339Nano, listed[0].FinishedAt); err != nil {
		t.Fatalf("list finished_at %q: %v", listed[0].FinishedAt, err)
	}
	if got := strings.TrimSpace(run(`{"api_version":1,"label":"com.barelyworkingcode.op.other"}`, driver, "list")); got != "[]" {
		t.Fatalf("list unmatched label: got %s, want []", got)
	}
	runJSON(fmt.Sprintf(`{"api_version":1,"name":%q,"resume":true}`, name), &res, "up")
	if res.State != "running" || strings.TrimSpace(run("", fakeDocker, "inspect", "--format", "{{.Id}}", name)) != id || len(creates()) != 1 {
		t.Fatalf("resume failed to reuse container %s: %+v creates=%d", id, res, len(creates()))
	}
	const marker = "public-pipe-marker-01"
	payload := marker + "\nsecond-line\n"
	if got := run(payload, driver, "pipe", name, "--attach"); got != payload {
		t.Fatalf("pipe stdout: got %q, want %q", got, payload)
	}
	argvBytes, err := os.ReadFile(pipeArgv)
	if err != nil {
		t.Fatal(err)
	}
	argv := strings.Split(strings.TrimSpace(string(argvBytes)), "\n")
	if !slices.Contains(argv, "-i") || slices.Contains(argv, "-t") || slices.Contains(argv, "--tty") || !slices.Contains(argv, "dev") || !slices.Contains(argv, "/work") || !slices.Contains(argv, "/usr/local/bin/op") || !slices.Contains(argv, "--attach") {
		t.Fatalf("pipe exec argv: %v", argv)
	}
	fx.AssertNoSecretLeak(t, tmp, marker)
	runJSON(req, &res, "destroy")
	if !res.Destroyed || strings.TrimSpace(run(`{"api_version":1,"label":""}`, driver, "list")) != "[]" {
		t.Fatalf("destroy/list: %+v", res)
	}

	// A manual host has no project label: named volume, no hardening, plain node command.
	box := fx.Name(t, "box")
	vol := box + "-work"
	var vs struct {
		Name, State string
		Created     bool
		Removed     bool
	}
	volReq := fmt.Sprintf(`{"api_version":1,"name":%q}`, vol)
	runJSON(volReq, &vs, "volume")
	if vs.State != "absent" {
		t.Fatalf("volume before create: got %+v", vs)
	}
	// evidence: a failed volume inspect was answered as an empty state with exit 0.
	denied := exec.Command(driver, "volume")
	denied.Env, denied.Stdin = env, strings.NewReader(`{"api_version":1,"name":"denied-work"}`)
	if out, err := denied.CombinedOutput(); err == nil || strings.TrimSpace(string(out)) != "permission denied" {
		t.Fatalf("volume with a failing inspect: %v: %s", err, out)
	}
	runJSON(fmt.Sprintf(`{"api_version":1,"name":%q,"labels":{"com.barelyworkingcode.op.node-id":"node-a"}}`, vol), &vs, "volume-create")
	if vs.Name != vol || !vs.Created {
		t.Fatalf("volume-create: got %+v", vs)
	}
	runJSON(volReq, &vs, "volume")
	if vs.State != "ours" {
		t.Fatalf("volume after create: got %+v", vs)
	}
	boxReq := fmt.Sprintf(`{"api_version":1,"name":%q,"image":"driver:docker","template":"worker","mounts":[{"source":%q,"target":"/work","volume":true}],"labels":{"com.barelyworkingcode.op.node-id":"node-a"},"host_key_sha256":"aaaaaaaaaaaaaaaa"}`, box, vol)
	runJSON(boxReq, &res, "up")
	if res.Name != box || res.State != "running" {
		t.Fatalf("manual host up: got %+v", res)
	}
	cc = creates()
	last := strings.Join(cc[len(cc)-1], " ")
	if !strings.Contains(last, "type=volume,source="+vol+",target=/work") || !strings.HasSuffix(last, "/usr/local/bin/op node up --foreground") || strings.Contains(last, "cap-drop") {
		t.Fatalf("manual host create: %s", last)
	}
	runJSON(fmt.Sprintf(`{"api_version":1,"name":%q}`, box), &res, "destroy")
	if !res.Destroyed {
		t.Fatalf("manual host destroy: %+v", res)
	}
	runJSON(volReq, &vs, "volume-rm")
	if !vs.Removed {
		t.Fatalf("volume-rm: got %+v", vs)
	}
	runJSON(volReq, &vs, "volume")
	if vs.State != "absent" {
		t.Fatalf("volume after rm: got %+v", vs)
	}

	for _, im := range [][3]string{{"op-worker:old", "worker", "2026-12-01T00:00:00Z"}, {"op-worker:new", "worker", "2026-12-09T00:00:00Z"}, {"op-other:x", "other", "2026-12-10T00:00:00Z"}} {
		run("", fakeDocker, "build", "--label", "com.barelyworkingcode.op.template="+im[1], "--label", "com.barelyworkingcode.op.built="+im[2], "-t", im[0], ".")
	}
	env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "OP_DOCKER_IMAGE=") })
	for tmpl, want := range map[string]string{"worker": "op-worker:new", "driver": "op-other:x"} {
		n := fx.Name(t, tmpl)
		r := strings.Replace(upReq, fmt.Sprintf(`"name":%q`, name), fmt.Sprintf(`"name":%q`, n), 1)
		runJSON(strings.Replace(r, `"template":"worker"`, fmt.Sprintf(`"template":%q`, tmpl), 1), &res, "up")
		runJSON(fmt.Sprintf(`{"api_version":1,"name":%q}`, n), &res, "status")
		if res.Image != want {
			t.Fatalf("template %s with no OP_DOCKER_IMAGE: got image %q, want %s", tmpl, res.Image, want)
		}
	}

	const envRef = "op-env-acme:0123456789ab"
	buildReq := fmt.Sprintf(`{"api_version":1,"ref":%q,"hash":"0123456789ab","os":"linux","arch":%q,"op_bin":%q,"spec":{"name":"acme","base":{"linux":"debian:trixie-slim"},"tools":{"jq":"latest"},"setup":{"linux":["echo ready"]}}}`, envRef, runtime.GOARCH, fx.Bin("op"))
	var built struct{ Image string }
	for range 2 {
		runJSON(buildReq, &built, "build")
		if built.Image != envRef {
			t.Fatalf("build: got %q, want %q", built.Image, envRef)
		}
	}
	var envBuilds int
	b, _ := os.ReadFile(filepath.Join(root, "engine", "calls.jsonl"))
	for _, ln := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var c fx.EngineCall
		if json.Unmarshal([]byte(ln), &c) == nil && len(c.Args) > 0 && c.Args[0] == "build" && slices.Contains(c.Args, envRef) {
			envBuilds++
		}
	}
	if envBuilds != 1 {
		t.Fatalf("docker build calls for %s: got %d, want 1", envRef, envBuilds)
	}
	cf, err := os.ReadFile(cfCopy)
	if err != nil {
		t.Fatal(err)
	}
	setupAt := bytes.Index(cf, []byte("RUN echo ready"))
	for _, l := range []string{" /home/dev/.op/node/tailnet && chown dev:dev /work && chown -R dev:dev /home/dev/.op\n", "ENV MISE_DATA_DIR=/home/dev/.local/share/mise\n", "ENV MISE_CONFIG_DIR=/home/dev/.config/mise\n", "ENV PATH=\"/home/dev/.local/share/mise/shims:"} {
		if at := bytes.Index(cf, []byte(l)); at < 0 || at > setupAt || bytes.Count(cf, []byte(l)) != 1 {
			t.Fatalf("Containerfile wants one %q before the setup step:\n%s", l, cf)
		}
	}
	direct := fx.Name(t, "dirref")
	r := strings.Replace(upReq, fmt.Sprintf(`"name":%q`, name), fmt.Sprintf(`"name":%q`, direct), 1)
	runJSON(strings.Replace(r, `"template":"worker"`, fmt.Sprintf(`"template":%q`, envRef), 1), &res, "up")
	runJSON(fmt.Sprintf(`{"api_version":1,"name":%q}`, direct), &res, "status")
	if res.Image != envRef {
		t.Fatalf("up direct ref: got image %q, want %q", res.Image, envRef)
	}
}
