package driver

// verb: start
// owns: drivers/tart

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeTart keeps each VM as $FAKE_TART_ROOT/<name>.json, refuses memory below 4096 MiB as Apple Virtualization does,
// and syntax-checks the guest script of tart exec /bin/sh -c instead of running it.
const fakeTart = `#!/bin/sh
set -eu
root=$FAKE_TART_ROOT
cmd=$1; shift
refuse() { echo "Error: LessThanMinimalResourcesError: VM should have 4294967296 bytes of memory at minimum" >&2; exit 1; }
case "$cmd" in
    list) jq -s '[.[] | {Name, State}]' "$root"/*.json;;
    clone) jq --arg n "$2" '.Name = $n | .MACAddress = "aa:bb:" + $n' "$root/$1.json" >"$root/$2.json";;
    get) cat "$root/$1.json";;
    set)
        vm="$root/$1.json"; shift
        [ ! -e "$root/set-fails" ] || refuse
        while [ $# -gt 1 ]; do
            case "$1" in --cpu) f=CPU;; --memory) f=Memory; [ "$2" -ge 4096 ] || refuse;; esac
            jq --arg f "$f" --argjson v "$2" '.[$f] = $v' "$vm" >"$vm.next" && mv "$vm.next" "$vm"
            shift 2
        done;;
    delete) rm "$root/$1.json";;
    stop) echo stop >>"$root/calls";;
    exec)
        [ "$2" != /bin/sync ] || echo sync >>"$root/calls"
        [ "$2" != /bin/sh ] || sh -n -c "$4"
        case "$*" in *"touch ready"*) echo setup >>"$root/calls";; esac;;
esac
`

// evidence: a live macOS Tart start with the default 2g worker memory failed in tart set and left an unmanaged VM behind.
// evidence: a live macOS Tart start failed to start the guest op node because an inner single quote split the guest script.
// evidence: stopping a Tart build before a guest sync can leave the old op binary on the next boot.
func TestTartUpMemoryFloor(t *testing.T) {
	t.Parallel()
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	bin, root := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tart"), []byte(fakeTart), 0o700); err != nil {
		t.Fatal(err)
	}
	golden := `{"Name":"op-macos-base","State":"stopped","CPU":4,"Memory":12288,"MACAddress":"aa:bb:base"}`
	if err := os.WriteFile(filepath.Join(root, "op-macos-base.json"), []byte(golden), 0o600); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	run := func(verb, body string) (int, string, string) {
		t.Helper()
		c := exec.Command(filepath.Join(repo, "drivers", "tart"), verb)
		c.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "FAKE_TART_ROOT="+root, "OP_STATE_DIR="+state)
		c.Stdin = strings.NewReader(body)
		var stdout, stderr bytes.Buffer
		c.Stdout, c.Stderr = &stdout, &stderr
		err := c.Run()
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), stdout.String(), stderr.String()
		}
		if err != nil {
			t.Fatalf("run drivers/tart %s: %v", verb, err)
		}
		return 0, stdout.String(), stderr.String()
	}

	if code, out, errOut := run("up", `{"api_version":1,"name":"w1","cpus":4,"memory":"2g"}`); code != 0 {
		t.Fatalf("up with 2g: exit %d: %s%s", code, out, errOut)
	}
	var status struct {
		MemoryBytes int64 `json:"memory_bytes"`
	}
	code, out, errOut := run("status", `{"api_version":1,"name":"w1"}`)
	if code != 0 || json.Unmarshal([]byte(out), &status) != nil {
		t.Fatalf("status w1: exit %d: %s%s", code, out, errOut)
	}
	if status.MemoryBytes != 12288<<20 {
		t.Fatalf("w1 memory: got %d bytes, want the golden 12288 MiB", status.MemoryBytes)
	}

	opBin := filepath.Join(t.TempDir(), "op")
	if err := os.WriteFile(opBin, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := run("build", `{"api_version":1,"ref":"img:1","op_bin":"`+opBin+`","spec":{"setup":{"macos":["touch ready"]}}}`); code != 0 {
		t.Fatalf("build: exit %d: %s%s", code, out, errOut)
	}
	if calls, err := os.ReadFile(filepath.Join(root, "calls")); err != nil || string(calls) != "setup\nsync\nstop\n" {
		t.Fatalf("build: tart calls %q (%v), want setup, then the guest flushed, then stop", calls, err)
	}

	// A failed tart set surfaces tart's error and leaves no clone behind.
	if err := os.WriteFile(filepath.Join(root, "set-fails"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = run("up", `{"api_version":1,"name":"w2","cpus":4,"memory":"2g"}`)
	if code != 1 || !strings.Contains(errOut, "LessThanMinimalResourcesError") {
		t.Fatalf("up w2 with failing set: exit %d, want 1 with tart's error: %s", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(root, "w2.json")); !os.IsNotExist(err) {
		t.Fatalf("failed up left the w2 clone behind: %v", err)
	}
}
