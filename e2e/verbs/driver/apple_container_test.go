package driver

// verb: start
// owns: drivers/apple-container

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// fakeContainer answers as Apple's container CLI 1.x does: one $FAKE_ROOT/<name>.json per container, one img file per image
// and a line per call. exec echoes its stdin, and create takes only flags the real CLI has.
const fakeContainer = `#!/bin/sh
set -eu
cd "$FAKE_ROOT"
echo "$*" >>calls
state() { jq --arg s "$2" '.status.state = $s' "$1.json" >next && mv next "$1.json"; }
case "$1 $2" in
    "system status") echo '{"status":"running"}'; exit;;
    "image inspect") cat "img-$3"; exit;;
esac
cmd=$1; shift
case "$cmd" in
    build) while [ "$1" != --tag ]; do shift; done; echo '[]' >"img-$2";;
    list) set -- *.json; [ -e "$1" ] || set -- /dev/null; jq -s . "$@";;
    start) state "$1" running;; stop) state "$3" stopped;;
    delete) rm "$2.json";;
    exec) cat;;
    create)
        name= cpus=4 mem=1g env='[]' labels='{}'
        while :; do
            case "$1" in
                --init) shift; continue;;
                --name) name=$2;; --cpus) cpus=$2;; --memory) mem=$2;;
                --env) env=$(echo "$env" | jq -c --arg v "$2" '. + [$v]');;
                --label) labels=$(echo "$labels" | jq -c --arg k "${2%%=*}" --arg v "${2#*=}" '.[$k] = $v');;
                --cap-drop|--user|--workdir|--entrypoint|--mount) ;;
                -*) echo "Error: Unknown option '$1'" >&2; exit 64;;
                *) break;;
            esac
            shift 2
        done
        jq -n --arg id "$name" --arg image "$1" --argjson cpus "$cpus" --argjson gib "${mem%g}" --argjson env "$env" --argjson labels "$labels" \
            '{id:$id, status:{state:"stopped"}, configuration:{image:{reference:$image}, labels:$labels, initProcess:{environment:$env},
              resources:{cpus:$cpus, memoryInBytes:($gib * 1073741824)}}}' >"$name.json";;
    *) exit 64;;
esac
`

// evidence: docs/CLI.md describes project workers on Apple's container CLI through driver:apple-container.
func TestAppleContainerDriverLifecycleOK(t *testing.T) {
	t.Parallel()
	bin, root, mirror := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "container"), []byte(fakeContainer), 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(stdin string, args ...string) string {
		t.Helper()
		c := exec.Command("../../../drivers/apple-container", args...)
		c.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "FAKE_ROOT="+root)
		c.Stdin = strings.NewReader(stdin)
		c.Stderr = os.Stderr
		out, err := c.Output()
		if err != nil {
			t.Fatalf("driver %v: %v: %s", args, err, out)
		}
		return string(out)
	}
	calls := func(cmd string) (out []string) {
		b, _ := os.ReadFile(filepath.Join(root, "calls"))
		for line := range strings.Lines(string(b)) {
			if strings.HasPrefix(line, cmd+" ") {
				out = append(out, strings.TrimSpace(line))
			}
		}
		return out
	}
	type result struct {
		Isolation, Arch, Image, Name, State string
		Build, Destroyed                    bool
		CPUs                                int
		MemoryBytes                         int64 `json:"memory_bytes"`
	}
	call := func(verb, fields string) (r result) {
		t.Helper()
		if out := run(`{"api_version":1`+fields+`}`, verb); json.Unmarshal([]byte(out), &r) != nil {
			t.Fatalf("decode %s: %s", verb, out)
		}
		return r
	}

	if r := call("info", ""); r.Isolation != "shared-kernel" || r.Arch != "arm64" || !r.Build {
		t.Fatalf("info: %+v", r)
	}
	const ref, payload = "op-env-acme:0123456789ab", "first-line\nsecond-line\n"
	for range 2 {
		if r := call("build", fmt.Sprintf(`,"ref":%q,"op_bin":%q,"spec":{"tools":{"jq":"latest"}}`, ref, fx.Bin("op"))); r.Image != ref {
			t.Fatalf("build: %+v, want image %s", r, ref)
		}
	}
	if n := len(calls("build")); n != 1 {
		t.Fatalf("container build calls: %d, want 1", n)
	}

	name := fx.Name(t, "acme")
	byName := fmt.Sprintf(`,"name":%q`, name)
	if r := call("up", byName+fmt.Sprintf(`,"image":"driver:apple-container","template":%q,"cpus":4,"memory":"2g","mounts":[{"source":%q,"target":"/mirror","readonly":true}],"labels":{"com.barelyworkingcode.op.node-id":"node-a","com.barelyworkingcode.op.project":"acme"},"host_key_sha256":"aaaa"`, ref, mirror)); r.Name != name || r.State != "running" {
		t.Fatalf("up: %+v", r)
	}
	create := calls("create")[0]
	for _, want := range []string{"--cap-drop ALL", "--entrypoint /usr/local/bin/op", "OP_HOST_KEY_SHA256=aaaa", "source=" + mirror + ",target=/mirror,readonly", ref + " node up --foreground --end-with-session 10s"} {
		if !strings.Contains(create, want) {
			t.Fatalf("create call missing %q: %s", want, create)
		}
	}
	if r := call("status", byName); r.State != "running" || r.CPUs != 4 || r.MemoryBytes != 2<<30 || r.Image != ref {
		t.Fatalf("status: %+v", r)
	}
	if got := run(payload, "pipe", name, "--attach"); got != payload {
		t.Fatalf("pipe: got %q, want %q", got, payload)
	}
	if want := "exec -i --user dev --workdir /work " + name + " /usr/local/bin/op node pipe --attach"; !slices.Contains(calls("exec"), want) {
		t.Fatalf("exec calls %q, want %q", calls("exec"), want)
	}
	stopped := call("stop", byName)
	all, other := run(`{"api_version":1,"label":""}`, "list"), run(`{"api_version":1,"label":"com.barelyworkingcode.op.other"}`, "list")
	var listed []result
	if json.Unmarshal([]byte(all), &listed) != nil || len(listed) != 1 || listed[0].Name != name || listed[0].State != "stopped" || stopped.State != "stopped" || other != "[]\n" {
		t.Fatalf("stop: %+v, then list %s, list of another label %s", stopped, all, other)
	}
	if r := call("up", byName+`,"resume":true`); r.State != "running" || len(calls("create")) != 1 {
		t.Fatalf("resume: %+v after %d creates, want running after 1", r, len(calls("create")))
	}
	if r, left := call("destroy", byName), run(`{"api_version":1}`, "list"); !r.Destroyed || left != "[]\n" {
		t.Fatalf("destroy: %+v, then list %s", r, left)
	}
}

// fakeContainerBuild snapshots the build context (Containerfile and any script files) before the driver cleans it up.
const fakeContainerBuild = `#!/bin/sh
set -eu
cd "$FAKE_ROOT"
case "$1 $2" in
    "system status") echo '{"status":"running"}'; exit;;
    "image inspect") [ -f "img-$3" ] || exit 1; exit;;
esac
[ "$1" = build ] || exit 64
file= tag= ctx=
while [ $# -gt 0 ]; do
    case "$1" in
        --file) file=$2; shift 2;;
        --tag) tag=$2; shift 2;;
        --progress|--label) shift 2;;
        *) ctx=$1; shift;;
    esac
done
rm -f Containerfile *.sh
cp "$file" Containerfile
for f in "$ctx"/*.sh; do
    [ -e "$f" ] || continue
    cp "$f" "$(basename "$f")"
done
touch "img-$tag"
`

// evidence: A 48.7 KB generated Dockerfile fails Apple's 16384-byte limit (apple/container#735).
func TestAppleContainerBuildExtractsOversizedSetupOK(t *testing.T) {
	t.Parallel()
	bin, root := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "container"), []byte(fakeContainerBuild), 0o700); err != nil {
		t.Fatal(err)
	}
	build := func(ref string, setups ...string) {
		t.Helper()
		arr, err := json.Marshal(setups)
		if err != nil {
			t.Fatal(err)
		}
		stdin := fmt.Sprintf(`{"api_version":1,"ref":%q,"op_bin":%q,"spec":{"setup":{"linux":%s}}}`, ref, fx.Bin("op"), arr)
		c := exec.Command("../../../drivers/apple-container", "build")
		c.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "FAKE_ROOT="+root)
		c.Stdin = strings.NewReader(stdin)
		c.Stderr = os.Stderr
		out, err := c.Output()
		if err != nil {
			t.Fatalf("build %s: %v: %s", ref, err, out)
		}
		var r struct{ Image string }
		if json.Unmarshal(out, &r) != nil || r.Image != ref {
			t.Fatalf("build %s: %s", ref, out)
		}
	}
	readFile := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	payload := "echo '" + strings.Repeat("x", 49152) + "'"
	build("op-env-big:0123456789ab", payload, "cd / && pwd", "pwd")
	df := readFile("Containerfile")
	if len(df) >= 16384 {
		t.Fatalf("Containerfile is %d bytes, want under 16384", len(df))
	}
	if strings.Contains(df, payload) {
		t.Fatal("oversized setup payload inlined in Containerfile")
	}
	for _, want := range []string{"COPY op-setup.sh /tmp/op-setup.sh", "RUN bash /tmp/op-setup.sh && rm -f /tmp/op-setup.sh"} {
		if !strings.Contains(df, want) {
			t.Fatalf("Containerfile missing %q:\n%s", want, df)
		}
	}
	script := readFile("op-setup.sh")
	if !strings.HasPrefix(script, "#!/bin/bash\nset -e\n") {
		t.Fatalf("script header: %q", script[:min(32, len(script))])
	}
	if n := strings.Count(script, "/bin/sh -c "); n != 3 {
		t.Fatalf("script has %d /bin/sh -c lines, want 3:\n%s", n, script)
	}
	// Each command runs in its own sh, so a cd does not leak into the next command.
	out, err := runExtractedScript(t, root)
	if err != nil {
		t.Fatalf("run op-setup.sh: %v: %s", err, out)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("op-setup.sh output: %d lines, want 3:", len(lines))
	}
	if lines[0] != strings.Repeat("x", 49152) || lines[1] != "/" || lines[2] != root {
		t.Fatalf("op-setup.sh output lines: first is %d x's, second %q, third %q; want big echo, /, %q", len(lines[0]), lines[1], lines[2], root)
	}

	// A failing command stops the script, as a failing RUN line stopped the build.
	build("op-env-fail:0123456789ab", "false && echo installed", "echo later", payload)
	if out, err := runExtractedScript(t, root); err == nil || strings.Contains(out, "installed") || strings.Contains(out, "later") {
		t.Fatalf("failing setup: err=%v, output %q; want non-zero exit, no installed/later", err, out)
	}

	// The threshold counts bytes, not characters: 8000 é are 16000 bytes but 8000 code points.
	mb := "echo '" + strings.Repeat("é", 8000) + "'"
	build("op-env-mb:0123456789ab", mb)
	if df := readFile("Containerfile"); len(df) >= 16384 {
		t.Fatalf("multibyte Containerfile is %d bytes, want under 16384", len(df))
	}
	// @sh quotes the payload, so check the é run reaches the script under a /bin/sh -c line.
	if script := readFile("op-setup.sh"); !strings.Contains(script, "/bin/sh -c ") || !strings.Contains(script, strings.Repeat("é", 8000)) {
		t.Fatal("multibyte setup payload missing from op-setup.sh")
	}

	build("op-env-small:0123456789ab", "echo ready")
	if df := readFile("Containerfile"); !strings.Contains(df, "RUN echo ready\n") {
		t.Fatalf("small setup not inlined:\n%s", df)
	}
	if _, err := os.Stat(filepath.Join(root, "op-setup.sh")); !os.IsNotExist(err) {
		t.Fatalf("small setup made a script file: %v", err)
	}
}

// runExtractedScript runs root/op-setup.sh with bash, from root, and returns its output.
func runExtractedScript(t *testing.T, root string) (string, error) {
	t.Helper()
	c := exec.Command("bash", filepath.Join(root, "op-setup.sh"))
	c.Dir = root
	out, err := c.CombinedOutput()
	return string(out), err
}
