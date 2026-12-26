package node

// verb: node sweep
// owns: internal/cli/node/node_sweep.go, internal/sweep/

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

const (
	sweepNodeLabel   = "com.barelyworkingcode.op.node-id"
	sweepOpLabel     = "com.barelyworkingcode.op"
	sweepDriverLabel = "com.barelyworkingcode.op.driver=docker"
)

type sweepItem struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type sweepDoc struct {
	DryRun     bool        `json:"dry_run"`
	Containers []sweepItem `json:"containers"`
	Volumes    []sweepItem `json:"volumes"`
	Images     []sweepItem `json:"images"`
	Kept       []sweepItem `json:"kept"`
}

func (d sweepDoc) removed(name string) bool {
	for _, l := range [][]sweepItem{d.Containers, d.Volumes, d.Images} {
		for _, i := range l {
			if i.Name == name {
				return true
			}
		}
	}
	return false
}

func (d sweepDoc) kept(name string, reason ...string) bool {
	for _, i := range d.Kept {
		if i.Name == name && (len(reason) == 0 || i.Reason == reason[0]) {
			return true
		}
	}
	return false
}

func sweepDocker(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	c := exec.Command("docker", args...)
	if stdin != "" {
		c.Stdin = strings.NewReader(stdin)
	}
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func dockerHas(kind, name string) bool {
	return exec.Command("docker", kind, "inspect", name).Run() == nil
}

// TestNodeSweepOK: a node's first automatic sweep is dry and writes sweep.json; op node sweep then removes this node's
// exited container and keeps what is not this node's. A plain op container rm of
// a stopped worker row with a tailnet device drops its device and node volume and keeps its /work.
func TestNodeSweepOK(t *testing.T) {
	f := fx.Load(t)
	// Work checks of a worker run `docker exec ... op node pipe`, which the fake engine does not run: a shim answers the
	// pipe (no sessions, a clean checkout) and passes every other call to the fake engine.
	shim := fx.PipeShim(t, "",
		fx.PipeMethod("ps", `{"sessions":[]}`),
		fx.PipeMethod("worker.status", `{"files":0,"checked":true}`),
	)
	n := f.StartNode(t, "op4", fx.NoJoin(), fx.Env("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH")))
	state := filepath.Join(n.Home, ".op")

	var first struct {
		DryRun  bool `json:"dry_run"`
		Removed int  `json:"removed"`
	}
	fx.Eventually(t, 15*time.Second, func() bool {
		b, err := os.ReadFile(filepath.Join(state, "sweep.json"))
		return err == nil && json.Unmarshal(b, &first) == nil
	})
	if !first.DryRun || first.Removed != 0 {
		t.Fatalf("first automatic sweep: %+v, want dry_run true and removed 0", first)
	}
	id, err := os.ReadFile(filepath.Join(state, "authz", "node.id"))
	if err != nil {
		t.Fatal(err)
	}
	nodeID := strings.TrimSpace(string(id))

	pre := fx.Name(t, "optest-"+f.Run+"-sw")
	own, plain, other := pre+"-own", pre+"-plain", pre+"-other"
	t.Cleanup(func() {
		for _, c := range []string{own, plain, other} {
			exec.Command("docker", "rm", "-f", c).Run()
		}
	})
	exited := func(name string, labels ...string) {
		t.Helper()
		args := []string{"run", "--name", name}
		for _, l := range labels {
			args = append(args, "--label", l)
		}
		sweepDocker(t, "", append(args, "debian:trixie-slim", "true")...)
	}
	exited(own, sweepDriverLabel, sweepNodeLabel+"="+nodeID, "com.barelyworkingcode.op.project="+pre)
	exited(plain, sweepDriverLabel)
	exited(other, sweepDriverLabel, sweepNodeLabel+"=ffffffffffffffff", "com.barelyworkingcode.op.project="+pre)

	// Two stopped workers with a recorded tailnet device. The API stand-in only records deletes.
	var mu sync.Mutex
	var deleted []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/oauth/token":
			w.Write([]byte(`{"access_token":"standin-token"}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v2/device/"):
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/api/v2/device/"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.Close)
	meshCfg := map[string]any{"name": n.Name}
	if b, err := os.ReadFile(filepath.Join(state, "mesh.json")); err == nil {
		if err := json.Unmarshal(b, &meshCfg); err != nil {
			t.Fatal(err)
		}
	}
	meshCfg["api_url"] = api.URL
	mb, _ := json.Marshal(meshCfg)
	if err := os.WriteFile(filepath.Join(state, "mesh.json"), mb, 0o600); err != nil {
		t.Fatal(err)
	}
	n.MustOpStdin(t, "tskey-client-standin-secret\n", "secret", "add", "tailscale-oauth")
	wk := fx.Name(t, "optest-"+f.Run+"-wk")
	w1, tmpl := wk+"-a", wk+"-t"
	image := "op-" + tmpl + ":1"
	t.Cleanup(func() {
		for _, c := range []string{w1} {
			exec.Command("docker", "rm", "-f", c).Run()
			exec.Command("docker", "volume", "rm", "-f", c+"-work", c+"-node").Run()
		}
		exec.Command("docker", "rmi", "-f", image).Run()
	})
	sweepDocker(t, "FROM scratch\n", "build", "-q", "-t", image, "-f", "-", t.TempDir())
	var hostsDoc struct {
		Hosts []any `json:"hosts"`
	}
	if hb, err := os.ReadFile(filepath.Join(state, "hosts.json")); err == nil {
		if err := json.Unmarshal(hb, &hostsDoc); err != nil {
			t.Fatal(err)
		}
	}
	for _, w := range []string{w1} {
		for _, v := range []string{w + "-work", w + "-node"} {
			sweepDocker(t, "", "volume", "create", "--label", sweepOpLabel+"=1", "--label", sweepNodeLabel+"="+nodeID, v)
		}
		sweepDocker(t, "", "run", "--name", w, "--label", sweepDriverLabel, "--label", sweepNodeLabel+"="+nodeID, "--label", "com.barelyworkingcode.op.project="+wk, image, "true")
		hostsDoc.Hosts = append(hostsDoc.Hosts, map[string]any{"name": w, "kind": "container", "container": map[string]any{
			"template": tmpl, "image": image, "lifetime": "persistent", "runtime": "driver:docker", "worker": true, "project": wk,
			"volume": w + "-work", "node_volume": w + "-node", "device_id": "dev-" + w,
		}})
	}
	hb, _ := json.Marshal(hostsDoc)
	if err := os.WriteFile(filepath.Join(state, "hosts.json"), hb, 0o600); err != nil {
		t.Fatal(err)
	}

	// A plain rm of a worker: the device and the node volume go, /work stays.
	var gone struct {
		Destroyed struct {
			Device string `json:"device"`
		} `json:"destroyed"`
	}
	rm := n.MustOpJSON(t, &gone, "container", "rm", w1, "--json")
	mu.Lock()
	seen := append([]string(nil), deleted...)
	mu.Unlock()
	if gone.Destroyed.Device != "dev-"+w1 || len(seen) != 1 || seen[0] != "dev-"+w1 {
		t.Fatalf("container rm %s: %s%s, API deletes %v, want device dev-%s deleted", w1, rm.Stdout, rm.Stderr, seen, w1)
	}
	if dockerHas("volume", w1+"-node") || !dockerHas("volume", w1+"-work") {
		t.Fatalf("after container rm %s: want the node volume gone and /work kept", w1)
	}

	sweep := func(args ...string) sweepDoc {
		t.Helper()
		var d sweepDoc
		n.MustOpJSON(t, &d, append([]string{"node", "sweep", "--json"}, args...)...)
		return d
	}
	if d := sweep("--dry-run"); !d.kept(own, "young") || !dockerHas("container", own) {
		t.Fatalf("default-age sweep kept %+v, want %s as young", d.Kept, own)
	}
	if r := n.MustOp(t, "node", "sweep", "--dry-run", "--older-than", "0s"); !strings.Contains(r.Stdout, "would remove container "+own) {
		t.Fatalf("dry-run text:\n%s", r.Stdout)
	}
	d := sweep("--dry-run", "--older-than", "0s")
	if !d.DryRun || !d.removed(own) {
		t.Fatalf("dry run lists %+v, want the own container", d)
	}
	if !dockerHas("container", own) {
		t.Fatal("a dry run removed something")
	}

	d = sweep("--older-than", "0s")
	if d.DryRun || !d.removed(own) {
		t.Fatalf("sweep lists %+v, want the own container removed", d)
	}
	if dockerHas("container", own) {
		t.Fatal("the own container is still there after the sweep")
	}
	if !dockerHas("container", plain) || !dockerHas("container", other) {
		t.Fatal("the sweep removed a container that must be kept")
	}
	if d.removed(other) {
		t.Fatalf("sweep lists %+v, want other node's container kept", d)
	}
}
