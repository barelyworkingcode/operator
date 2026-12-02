//go:build !windows

package cloudhv

import (
	"context"
	_ "embed"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
)

// The pool file the host's setup writes.
const poolFile = `# Columns: SLOT TAP IP CIDR GW MAC DNS1 DNS2
0 op-vm-tap0 10.77.0.10 10.77.0.10/24 10.77.0.1 02:77:00:00:00:0a 1.1.1.1 9.9.9.9
1 op-vm-tap1 10.77.0.11 10.77.0.11/24 10.77.0.1 02:77:00:00:00:0b 1.1.1.1 9.9.9.9
`

// Two running VMs hold two TAPs; the TAP of a VM whose VMM has ended goes to the next one, and release frees it.
func TestLeasesOK(t *testing.T) {
	pool, err := parsePool([]byte(poolFile))
	if err != nil || len(pool) != 2 || pool[1].Mask != "255.255.255.0" {
		t.Fatalf("pool %+v: %v", pool, err)
	}
	l := leases{dir: t.TempDir()}
	running := map[string]bool{"a": true, "b": true}
	alive := func(name string) bool { return running[name] }
	a, err := l.acquire("a", pool, alive)
	if err != nil {
		t.Fatal(err)
	}
	b, err := l.acquire("b", pool, alive)
	if err != nil || b.Tap == a.Tap {
		t.Fatalf("b got %s beside a's %s: %v", b.Tap, a.Tap, err)
	}
	running["a"] = false // a's VMM ended, after a host reboot say
	old := time.Now().Add(-2 * leaseGrace)
	if err := os.Chtimes(filepath.Join(l.dir, a.Tap), old, old); err != nil {
		t.Fatal(err)
	}
	if c, err := l.acquire("c", pool, alive); err != nil || c.Tap != a.Tap {
		t.Fatalf("c got %s, want a's freed %s: %v", c.Tap, a.Tap, err)
	}
	if err := l.release("c"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(l.dir, a.Tap)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("lease of %s after release: %v", a.Tap, err)
	}
}

// The API client reaches the VMM's REST endpoints over its Unix socket.
func TestAPIClientOK(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "api.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		seen = append(seen, req.Method+" "+req.URL.Path)
	})}
	go srv.Serve(ln)
	defer srv.Close()
	api := apiClient{sock: sock}
	if err := api.ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := api.put(context.Background(), "vm.power-button"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"GET /api/v1/vmm.ping", "PUT /api/v1/vm.power-button"}; !slices.Equal(seen, want) {
		t.Errorf("requests %v, want %v", seen, want)
	}
}

// A VM's record lists through Inventory with its labels, an image through Images, and the VMM's command
// line holds the disks in order and no secret.
func TestInventoryAndArgsOK(t *testing.T) {
	r := &Runtime{dir: t.TempDir(), kernel: "/k/vmlinux", pool: "/p"}
	if err := os.MkdirAll(filepath.Join(r.dir, "images"), 0o700); err != nil {
		t.Fatal(err)
	}
	ref := "op-worker:abc"
	if err := os.WriteFile(r.imageFile(ref), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{container.TemplateLabel: "worker"}
	if err := atomicfile.WriteJSON(r.imageMeta(ref), image{Ref: ref, Labels: labels}, 0o644); err != nil {
		t.Fatal(err)
	}
	inst := instance{Name: "p-1", Image: ref, CPUs: 2, MemoryMiB: 2048, Network: true, HostKeySum: strings.Repeat("a", 64),
		Labels: map[string]string{container.TopicLabel: "t1"}, Mounts: []string{"/mirror"}}
	if err := os.MkdirAll(r.instanceDir(inst.Name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.save(inst); err != nil {
		t.Fatal(err)
	}
	held, err := r.Containers(context.Background(), container.TopicLabel)
	if err != nil || len(held) != 1 || held[0].Name != "p-1" || held[0].State != "exited" || held[0].FinishedAt.IsZero() {
		t.Fatalf("containers %+v: %v", held, err)
	}
	images, err := r.Images(context.Background())
	if err != nil || len(images) != 1 || images[0].Labels[container.TemplateLabel] != "worker" {
		t.Fatalf("images %+v: %v", images, err)
	}
	lease := slot{Tap: "op-vm-tap0", IP: "10.77.0.10", GW: "10.77.0.1", Mask: "255.255.255.0", MAC: "02:77:00:00:00:0a", DNS1: "1.1.1.1", DNS2: "9.9.9.9"}
	args := strings.Join(r.args(inst, r.imageFile(ref), &lease), " ")
	if got := goldenText(args, r.dir); got != strings.TrimSpace(argsGolden) {
		t.Errorf("VMM args differ from testdata/args.golden; received:\n%s", got)
	}
	if strings.Contains(args, inst.HostKeySum) {
		t.Errorf("VMM args hold the host key hash: %s", args)
	}
	r.stateDir = t.TempDir()
	for _, nested := range []bool{true, false} {
		iso := hosts.Isolation{Minimum: "vm", Offers: map[string]string{"vm": "cloudhv"}, Nested: nested}
		if err := hosts.SetIsolation(r.stateDir, hosts.Local, iso); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(strings.Join(r.args(inst, r.imageFile(ref), &lease), " "), "--cpus boot=2,nested=on "); got != nested {
			t.Errorf("nested=%v: args carry nested=on: %v", nested, got)
		}
	}
}

//go:embed testdata/args.golden
var argsGolden string

// A private folder (op-node.service runs with UMask=0077) is copied for a snapshot disk with modes dev in the
// guest can read, its contents and links kept.
func TestReadableCopyOK(t *testing.T) {
	src := filepath.Join(t.TempDir(), "mirror.git")
	for _, d := range []string{src, filepath.Join(src, "objects")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "objects", "pack"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "hook"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("objects/pack", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "tree")
	if _, err := readableCopy(src, dst); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]os.FileMode{".": 0o755, "objects": 0o755, "objects/pack": 0o644, "hook": 0o755} {
		if fi, err := os.Stat(filepath.Join(dst, rel)); err != nil || fi.Mode().Perm() != want {
			t.Errorf("mode of %s: %v, want %v (%v)", rel, fi.Mode().Perm(), want, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dst, "link")); err != nil || string(b) != "data" {
		t.Errorf("the link reads %q: %v", b, err)
	}
}

// goldenText puts <dir> for the test's folders, <tmp> for a temporary file name and <n> for a temporary name's random part.
func goldenText(s, dir string) string {
	s = strings.ReplaceAll(s, dir, "<dir>")
	s = regexp.MustCompile(`/tmp/[^ \n]*`).ReplaceAllString(s, "<tmp>")
	s = regexp.MustCompile(`-[0-9]{6,}`).ReplaceAllString(s, "-<n>")
	return strings.TrimSpace(s)
}
