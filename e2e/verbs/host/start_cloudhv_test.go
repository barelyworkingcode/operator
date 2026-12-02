//go:build kvm

package host

// verb: start
// owns: internal/container/cloudhv/cloudhv.go, internal/container/cloudhv/build.go, internal/container/cloudhv/vsock.go, internal/container/cloudhv/tap.go, internal/vminit/init_linux.go

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// TestStartCloudHVWorker runs a vm-mode worker in a Cloud Hypervisor VM on a Linux KVM host: build, start,
// clone, tailnet join (on the dev tailnet), stop, resume, kill and sweep.
// evidence: the end-to-end run of a cloudhv worker.
func TestStartCloudHVWorker(t *testing.T) {
	if _, err := os.Stat("/etc/op-vm/pool.conf"); os.IsNotExist(err) {
		t.Log("/etc/op-vm/pool.conf is absent; skipping cloudhv VM test")
		return
	}
	f := fx.Load(t)
	n := containerWorkerNode(t, f, "container")
	if r := n.Op(t, "node", "set", "local", "--isolation", "vm", "--offers", "vm=cloudhv"); r.Exit != 0 {
		t.Fatalf("node set local --isolation vm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	// On the dev tailnet (optest run --kvm --net tailscale) the node can mint a worker key, and the VM joins through its
	// own egress. loopnet is a folder the VM cannot see, so a loop run proves no join.
	tailnet := f.Tailscale()
	if tailnet {
		if r := n.OpStdin(t, fx.WireSecret(t)+"\n"+fx.WireChiefSecret(t)+"\n", "setup", "--json", "--name", n.Name); r.Exit != 0 {
			t.Fatalf("op setup: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	}
	dir, head := fx.GitRepo(t, true)
	key := workerKey(dir)
	if r := n.Op(t, "project", "create", key, "--scope", "local", "--dir", dir, "--tool", "claude"); r.Exit != 0 {
		t.Fatalf("project create %s: exit %d: %s%s", key, r.Exit, r.Stdout, r.Stderr)
	}
	host := key + "-1"
	vmDir := filepath.Join(n.Home, ".op", "vm", "instances", host)
	t.Cleanup(func() {
		n.Op(t, "container", "rm", host, "--destroy", "--yes")
		n.Op(t, "project", "rm", key)
	})
	if r := n.Op(t, "template", "build", "worker"); r.Exit != 0 {
		t.Fatalf("template build worker: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "start", "local", "claude", "--dir", dir, "--name", "a"); r.Exit != 0 || strings.TrimSpace(r.Stdout) != host+"/a" {
		t.Fatalf("start in vm mode: exit %d, stdout %q, want %s/a: %s", r.Exit, r.Stdout, host, r.Stderr)
	}
	if _, err := os.Stat(filepath.Join(vmDir, "overlay.ext4")); err != nil {
		t.Fatalf("the worker is not a cloudhv VM: %v", err)
	}
	// The clone came from the mirror's snapshot disk, over the vsock channel: no host folder is mounted.
	if r := n.Op(t, "container", "shell", host, "--", "git", "-C", "/work", "rev-parse", "HEAD"); r.Exit != 0 || strings.TrimSpace(r.Stdout) != head {
		t.Fatalf("clone HEAD in the VM: exit %d, got %q, want %q: %s", r.Exit, r.Stdout, head, r.Stderr)
	}
	if r := n.Op(t, "container", "shell", host, "--", "id", "-u"); r.Exit != 0 || strings.TrimSpace(r.Stdout) != "1000" {
		t.Fatalf("the node's user in the VM: exit %d, got %q, want 1000: %s", r.Exit, r.Stdout, r.Stderr)
	}
	if tailnet {
		fx.Eventually(t, 2*time.Minute, func() bool { return workerTagged(t, n, host) })
	}
	if r := n.Op(t, "stop", host+"/a"); r.Exit != 0 {
		t.Fatalf("stop: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "resume", host+"/a"); r.Exit != 0 {
		t.Fatalf("resume: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	// A kill retires the clean worker: its VM, disks and TAP lease go.
	if r := n.Op(t, "kill", host+"/a"); r.Exit != 0 {
		t.Fatalf("kill: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	fx.Eventually(t, time.Minute, func() bool { _, err := os.Stat(vmDir); return os.IsNotExist(err) })
	leases, _ := os.ReadDir(filepath.Join(n.Home, ".op", "vm", "leases"))
	for _, l := range leases {
		if b, _ := os.ReadFile(filepath.Join(n.Home, ".op", "vm", "leases", l.Name())); strings.TrimSpace(string(b)) == host {
			t.Errorf("TAP %s is still leased to %s after the kill", l.Name(), host)
		}
	}
	if r := n.Op(t, "node", "sweep", "--json"); r.Exit != 0 || !strings.Contains(r.Stdout, "cloudhv") {
		t.Fatalf("node sweep: exit %d, want cloudhv swept: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

// workerTagged reports whether op node ls on n lists host as a tailnet device tagged tag:op-worker.
func workerTagged(t *testing.T, n *fx.Node, host string) bool {
	r := n.Op(t, "node", "ls", "--json")
	var d struct {
		Hosts []struct {
			Name string `json:"name"`
			Mesh struct {
				Tags []string `json:"tags"`
			} `json:"mesh"`
		} `json:"hosts"`
	}
	if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &d) != nil {
		return false
	}
	for _, h := range d.Hosts {
		if h.Name == host && slices.Contains(h.Mesh.Tags, "tag:op-worker") {
			return true
		}
	}
	return false
}

var imageRefUnsafe = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// TestCloudHVLifecycle boots a real cloudhv VM without networking, buildah, or TAPs (op built -tags vmtest),
// runs id -u over the vsock shell, tears it down, and checks VM dir, leases, and node sweep.
// evidence: nested KVM lifecycle check of cloudhv VM bring-up, vsock shell, and teardown.
func TestCloudHVLifecycle(t *testing.T) {
	f := fx.Load(t)
	n := f.StartNode(t, "op4", fx.NoJoin())
	if r := n.Op(t, "node", "set", "local", "--isolation", "vm", "--offers", "vm=cloudhv"); r.Exit != 0 {
		t.Fatalf("node set local --isolation vm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() {
		n.Op(t, "container", "rm", "vm-1", "--destroy", "--yes")
		n.Op(t, "template", "destroy", "vm-smoke")
	})
	if r := n.Op(t, "template", "create", "vm-smoke", "--cpus", "1", "--memory", "512m", "--json"); r.Exit != 0 {
		t.Fatalf("template create vm-smoke: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r := n.Op(t, "template", "show", "vm-smoke", "--json")
	if r.Exit != 0 {
		t.Fatalf("template show vm-smoke: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Image string `json:"image"`
	}
	r.JSON(t, &doc)
	writeMinimalRootfs(t, n.Home, doc.Image)
	if r := n.Op(t, "container", "add", "container", "vm-1", "--template", "vm-smoke", "--ephemeral"); r.Exit != 0 {
		t.Fatalf("container add vm-1: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	vmDir := filepath.Join(n.Home, ".op", "vm", "instances", "vm-1")
	if _, err := os.Stat(filepath.Join(vmDir, "overlay.ext4")); err != nil {
		t.Fatalf("overlay.ext4 missing after container add: %v", err)
	}
	if r := n.Op(t, "container", "up", "vm-1"); r.Exit != 0 {
		t.Fatalf("container up vm-1: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "container", "shell", "vm-1", "--", "id", "-u"); r.Exit != 0 || strings.TrimSpace(r.Stdout) != "1000" {
		t.Fatalf("container shell id -u: exit %d, stdout %q, want 1000: %s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "container", "down", "vm-1"); r.Exit != 0 {
		t.Fatalf("container down vm-1: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if _, err := os.Stat(vmDir); !os.IsNotExist(err) {
		t.Fatalf("vmDir %s still exists after down: %v", vmDir, err)
	}
	if leases, _ := os.ReadDir(filepath.Join(n.Home, ".op", "vm", "leases")); len(leases) > 0 {
		for _, l := range leases {
			if l.Name() != ".lock" {
				t.Errorf("lease %s left after down", l.Name())
			}
		}
	}
	if r := n.Op(t, "node", "sweep", "--json"); r.Exit != 0 || !strings.Contains(r.Stdout, "cloudhv") {
		t.Fatalf("node sweep: exit %d, want cloudhv swept: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

func writeMinimalRootfs(t *testing.T, home, ref string) {
	t.Helper()
	stage := t.TempDir()
	for _, d := range []string{"dev", "proc", "sys", "mnt", "run", "tmp", "etc", "root", "home/dev", "work", "bin", "usr/local/bin"} {
		if err := os.MkdirAll(filepath.Join(stage, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, bin := range [][2]string{
		{filepath.Join(os.Getenv("OPTEST_BIN"), "op"), filepath.Join(stage, "usr/local/bin/op")},
		{"/bin/busybox", filepath.Join(stage, "bin/busybox")},
	} {
		data, err := os.ReadFile(bin[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bin[1], data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, link := range []string{"sh", "id"} {
		if err := os.Symlink("busybox", filepath.Join(stage, "bin", link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(stage, "etc/passwd"), []byte("root:x:0:0:root:/root:/bin/sh\ndev:x:1000:1000:dev:/home/dev:/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "etc/group"), []byte("root:x:0:\ntty:x:5:\ndev:x:1000:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mke2fs, err := exec.LookPath("mke2fs")
	if err != nil {
		t.Fatalf("mke2fs not found on PATH: %v", err)
	}
	imgDir := filepath.Join(home, ".op", "vm", "images")
	if err := os.MkdirAll(imgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	base := imageRefUnsafe.ReplaceAllString(ref, "_")
	ext4 := filepath.Join(imgDir, base+".ext4")
	if out, err := exec.Command(mke2fs, "-q", "-t", "ext4", "-d", stage, "-E", "root_owner=0:0", ext4, "64M").CombinedOutput(); err != nil {
		t.Fatalf("mke2fs: %v: %s", err, out)
	}
	if err := os.Chmod(ext4, 0o644); err != nil {
		t.Fatal(err)
	}
	meta, err := json.Marshal(map[string]any{
		"ref":    ref,
		"labels": map[string]string{"operator.template": "vm-smoke"},
		"built":  time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imgDir, base+".json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
}
