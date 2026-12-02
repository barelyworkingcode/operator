package cloudhv

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/container"
)

// Captured buildah 1.39.3 "buildah inspect --type image <tag>" output (neutral image/paths).
const buildah139Inspect = `{
    "Type": "buildah 0.0.1",
    "FromImage": "localhost/op-worker:abc",
    "FromImageID": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    "FromImageDigest": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    "Config": "{\"architecture\":\"amd64\",\"config\":{\"Env\":[\"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin\",\"LANG=C.UTF-8\",\"OP_WORKER=1\"]}}",
    "Manifest": "",
    "Container": "",
    "ContainerID": "",
    "MountPoint": "",
    "ProcessLabel": "",
    "MountLabel": "",
    "ImageAnnotations": {},
    "ImageCreatedBy": "",
    "OCIv1": {
        "created": "2026-01-01T00:00:00Z",
        "architecture": "amd64",
        "os": "linux",
        "config": {
            "Env": [
                "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
                "LANG=C.UTF-8",
                "OP_WORKER=1"
            ],
            "WorkingDir": "/work",
            "Labels": {
                "operator.template": "worker"
            }
        },
        "rootfs": {
            "type": "layers",
            "diff_ids": [
                "sha256:0000000000000000000000000000000000000000000000000000000000000000"
            ]
        }
    },
    "Docker": {
        "created": "2026-01-01T00:00:00Z",
        "config": {
            "Env": [
                "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
                "LANG=C.UTF-8",
                "OP_WORKER=1"
            ]
        }
    },
    "DefaultMountsFilePath": "",
    "Isolation": "",
    "NamespaceOptions": [],
    "Capabilities": [],
    "ConfigureNetwork": "",
    "CNIPluginPath": "",
    "CNIConfigDir": "",
    "IDMappingOptions": {
        "HostUIDMapping": true,
        "HostGIDMapping": true,
        "UIDMap": null,
        "GIDMap": null
    },
    "History": null,
    "Devices": null
}`

// The test binary stands in for the VMM, buildah and mke2fs when it runs under their names (testHost links them).
// As the VMM it serves its API and vsock sockets when FAKE_VMM_API is 1, and in every case lives until killed.
// With FAKE_ARGV_LOG set, each tool also appends its command line to that file, for the golden argv check.
func TestMain(m *testing.M) {
	if log := os.Getenv("FAKE_ARGV_LOG"); log != "" && slices.Contains([]string{"mke2fs", buildahBin, chBin}, filepath.Base(os.Args[0])) {
		if f, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintln(f, filepath.Base(os.Args[0]), strings.Join(os.Args[1:], " "))
			f.Close()
		}
	}
	switch filepath.Base(os.Args[0]) {
	case "mke2fs":
		os.Exit(0)
	case buildahBin:
		if len(os.Args) > 1 {
			switch os.Args[1] {
			case "build", "rmi":
				os.Exit(0)
			case "inspect":
				// buildah 1.39 has no json template function; reject --format with {{json ...}}.
				if slices.Contains(os.Args, "--format") {
					fmt.Fprintln(os.Stderr, `Error: Template parsing error: template: format:1: function "json" not defined`)
					os.Exit(125)
				}
				fmt.Println(buildah139Inspect)
				os.Exit(0)
			case "unshare":
				// Arguments end with: sh <tag> <tmp> <mke2fs>.
				if len(os.Args) >= 2 {
					_ = os.WriteFile(os.Args[len(os.Args)-2], nil, 0o600)
				}
				os.Exit(0)
			}
		}
		os.Exit(1)
	case chBin:
		for i := 0; os.Getenv("FAKE_VMM_API") == "1" && i+1 < len(os.Args); i++ {
			_, path, ok := strings.Cut(os.Args[i+1], "socket=")
			if os.Args[i] == "--api-socket" {
				path, ok = strings.CutPrefix(os.Args[i+1], "path=")
			}
			if (os.Args[i] == "--api-socket" || os.Args[i] == "--vsock") && ok {
				if ln, err := net.Listen("unix", path); err == nil && os.Args[i] == "--api-socket" {
					go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						if os.Getenv("FAKE_VMM_EXIT_ON_PING") == "1" {
							w.WriteHeader(http.StatusOK)
							go func() { time.Sleep(20 * time.Millisecond); os.Exit(0) }()
						}
					}))
				}
			}
		}
		time.Sleep(time.Hour)
	}
	os.Exit(m.Run())
}

// testHost is a machine with KVM and every tool, the tools being this test binary.
func testHost(t *testing.T) (*Runtime, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{chBin, buildahBin, "mke2fs"} {
		if err := os.Symlink(self, filepath.Join(bin, n)); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"vmlinux", "pool.conf"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(poolFile), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := &Runtime{stateDir: dir, dir: filepath.Join(dir, "vm"), kernel: filepath.Join(dir, "vmlinux"), pool: filepath.Join(dir, "pool.conf"), host: host{
		lookPath:      func(n string) (string, error) { return filepath.Join(bin, n), nil },
		openKVM:       func() error { return nil },
		stat:          func(p string) error { _, err := os.Stat(p); return err },
		tapOwner:      func(string) (int, error) { return os.Getuid(), nil },
		requiredSlice: func() string { return "" },
		ownCgroup:     func() string { return "0::/user.slice" },
	}}
	return r, bin
}

// startable makes the image and the VM w-1 on r.
func startable(t *testing.T, r *Runtime) {
	t.Helper()
	ref := "op-worker:abc"
	if err := os.MkdirAll(filepath.Join(r.dir, "images"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.imageFile(ref), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := atomicfile.WriteJSON(r.imageMeta(ref), image{Ref: ref}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.Create(context.Background(), container.CreateSpec{Name: "w-1", Image: ref, HostKeySum: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
}

// Building an image decodes OCIv1.config.Env from buildah 1.39 inspect JSON (no --format {{json}}).
// A VM started through the node's launcher has its folder 0700 and its API and vsock sockets 0600; Destroy ends
// it and frees its TAP.
func TestStartOK(t *testing.T) {
	t.Setenv("FAKE_VMM_API", "1")
	r, bin := testHost(t)
	argv := filepath.Join(t.TempDir(), "argv")
	t.Setenv("FAKE_ARGV_LOG", argv)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	const ref = "op-worker:abc"
	if err := r.Build(context.Background(), container.BuildSpec{
		Tag:        ref,
		File:       "Containerfile",
		ContextDir: t.TempDir(),
		Labels:     map[string]string{container.TemplateLabel: "worker"},
	}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	im, err := r.readImage(ref)
	if err != nil {
		t.Fatalf("readImage: %v", err)
	}
	wantEnv := []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"LANG=C.UTF-8",
		"OP_WORKER=1",
	}
	if !slices.Equal(im.Env, wantEnv) {
		t.Fatalf("image env %v, want %v", im.Env, wantEnv)
	}
	if err := r.Create(context.Background(), container.CreateSpec{Name: "w-1", Image: ref, HostKeySum: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
	// The node launches the VM: Start asks it over the launcher socket.
	stop, err := r.ServeLaunches(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if fi, err := os.Stat(filepath.Join(r.dir, launchSock)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("launcher socket: %v", err)
	}
	if err := r.Start(context.Background(), "w-1"); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]os.FileMode{"": 0o700, "api.sock": 0o600, "vsock.sock": 0o600} {
		if fi, err := os.Stat(r.file("w-1", f)); err != nil || fi.Mode().Perm() != want {
			t.Errorf("mode of %q: %v, want %v (%v)", f, fi.Mode().Perm(), want, err)
		}
	}
	if err := r.Destroy(context.Background(), "w-1"); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(r.leases().dir); len(entries) > 1 { // .lock only
		t.Errorf("leases after Destroy: %v", entries)
	}
	b, err := os.ReadFile(argv)
	if err != nil {
		t.Fatal(err)
	}
	if got := goldenText(string(b), filepath.Dir(filepath.Dir(r.dir))); got != strings.TrimSpace(startGolden) {
		t.Errorf("buildah and VMM command lines differ from testdata/start.golden; received:\n%s", got)
	}
	t.Setenv("FAKE_VMM_EXIT_ON_PING", "1")
	if err := r.Create(context.Background(), container.CreateSpec{Name: "w-2", Image: ref, HostKeySum: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(context.Background(), "w-2"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		entries, _ := os.ReadDir(r.leases().dir)
		var inst instance
		if raw, err := os.ReadFile(r.file("w-2", "instance.json")); err == nil {
			_ = json.Unmarshal(raw, &inst)
		}
		if len(entries) <= 1 && !inst.Finished.IsZero() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("self-exited VMM did not release TAP/Finished within 5s: leases=%d finished=%v", len(entries), inst.Finished)
		}
	}
	pool, _ := r.readPool()
	if err := os.Remove(r.file("w-2", "instance.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.leases().acquire("w-2", pool, r.alive); err != nil {
		t.Fatal(err)
	}
	if err := r.Destroy(context.Background(), "w-2"); err != nil {
		t.Fatalf("Destroy partial instance: %v", err)
	}
	entries, _ := os.ReadDir(r.leases().dir)
	if _, err := os.Stat(r.instanceDir("w-2")); !errors.Is(err, os.ErrNotExist) || len(entries) > 1 {
		t.Errorf("partial Destroy left dir (%v) or leases (%v)", err, entries)
	}
}

//go:embed testdata/start.golden
var startGolden string

// A start whose VMM runs but does not answer in time ends that VMM before its TAP is freed.
func TestStartEndsUnansweringVMM(t *testing.T) {
	t.Setenv("FAKE_VMM_API", "0")
	r, _ := testHost(t)
	startable(t, r)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := r.Start(ctx, "w-1"); err == nil {
		t.Fatal("Start of a VMM that never answers succeeded")
	}
	if r.alive("w-1") {
		t.Error("the VMM still runs after the failed start")
	}
	if entries, _ := os.ReadDir(r.leases().dir); len(entries) > 1 {
		t.Errorf("leases after the failed start: %v", entries)
	}
}

// Without one of KVM, the VMM, buildah, mke2fs, the kernel or the pool, Check fails as unavailable (exit 5),
// naming the piece and its fix, in cloudhv's own words. A TAP that is not the account's counts as missing.
func TestCheckFailsClosed(t *testing.T) {
	missing := errors.New("missing")
	for piece, broken := range map[string]func(r *Runtime){
		"/dev/kvm": func(r *Runtime) { r.host.openKVM = func() error { return missing } },
		chBin:      func(r *Runtime) { r.host.lookPath = without(r.host.lookPath, chBin) },
		buildahBin: func(r *Runtime) { r.host.lookPath = without(r.host.lookPath, buildahBin) },
		"mke2fs": func(r *Runtime) {
			r.host.lookPath = without(r.host.lookPath, "mke2fs")
			r.host.stat = func(string) error { return missing }
		},
		"kernel":       func(r *Runtime) { r.kernel += ".gone" },
		"TAP pool":     func(r *Runtime) { r.pool += ".gone" },
		"owned by uid": func(r *Runtime) { r.host.tapOwner = func(string) (int, error) { return os.Getuid() + 1, nil } },
	} {
		r, _ := testHost(t)
		broken(r)
		err := r.Check(context.Background())
		if !errors.Is(err, container.ErrUnavailable) || !strings.Contains(err.Error(), piece) || strings.Contains(err.Error(), "Docker") || !strings.Contains(err.Error(), "fix: ") {
			t.Errorf("Check without %s: %v", piece, err)
		}
	}
}

func without(look func(string) (string, error), name string) func(string) (string, error) {
	return func(n string) (string, error) {
		if n == name {
			return "", errors.New("not found")
		}
		return look(n)
	}
}

// Where op launches a VM is the host's to say. On a host that keeps the account's VMs in op-workers.slice, a start
// with no node to ask (the node stopped cleanly, its socket gone) fails with exit 5 and launches nothing outside the
// slice; so does a socket left by a node that died; and an exit-5 refusal of the node's launcher stays exit 5.
func TestStartFailsClosedOutsideTheSlice(t *testing.T) {
	r, _ := testHost(t)
	r.host.requiredSlice = func() string { return "op-workers.slice" }
	startable(t, r)
	stop, err := r.ServeLaunches(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	stop() // a clean stop of the node removes its socket
	if err := r.Start(context.Background(), "w-1"); !errors.Is(err, container.ErrUnavailable) {
		t.Errorf("Start with the node stopped: %v, want unavailable", err)
	}
	ln, err := net.Listen("unix", filepath.Join(r.dir, launchSock))
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close() // a node that died left its socket
	if err := r.Start(context.Background(), "w-1"); !errors.Is(err, container.ErrUnavailable) {
		t.Errorf("Start with a dead launcher: %v, want unavailable", err)
	}
	if _, err := os.Stat(r.file("w-1", "vmm.pid")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a VMM was launched outside the slice: %v", err)
	}
	node, _ := testHost(t)
	node.dir = r.dir
	node.host.openKVM = func() error { return errors.New("no access") }
	stop, err = node.ServeLaunches(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := r.Start(context.Background(), "w-1"); !errors.Is(err, container.ErrUnavailable) || !strings.Contains(err.Error(), "/dev/kvm") {
		t.Errorf("the node's refusal arrived as %v, want unavailable naming /dev/kvm", err)
	}
}
