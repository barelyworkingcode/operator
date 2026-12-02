package host

// verb: container rm
// owns: internal/cli/host/host_rm.go

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// evidence: offline tailnet devices with no host entry stayed in op node ls.
func TestContainerRmFails(t *testing.T) {
	// Not parallel: op writes hosts.json with no lock, so two host adds at once lose one.
	f := fx.Load(t)
	// Offline tailnet devices with no host entry, on a node whose container runtime errors: an exact device name and a
	// bare name each delete their own device, and the twin stays. The box has no tailnet API: a stand-in serves it.
	netDir := t.TempDir()
	ctl := f.StartNode(t, "rmctl", fx.LoopNet(netDir))
	var mu sync.Mutex
	var deleted, stale []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/oauth/token":
			w.Write([]byte(`{"access_token":"standin-token"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v2/device/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v2/device/")
			json.NewEncoder(w).Encode(map[string]any{"id": id, "hostname": "op-" + strings.TrimPrefix(id, "dev-"), "tags": []string{"tag:op-untrusted"}})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v2/device/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v2/device/")
			deleted = append(deleted, id)
			stale = slices.DeleteFunc(stale, func(h string) bool { return "dev-"+h == id })
			os.Remove(filepath.Join(netDir, "op-"+strings.TrimPrefix(id, "dev-")+".json"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.Close)
	mesh := filepath.Join(ctl.Home, ".op", "mesh.json")
	b, err := os.ReadFile(mesh)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["api_url"] = api.URL
	b, _ = json.Marshal(cfg)
	if err := os.WriteFile(mesh, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := ctl.OpStdin(t, "tskey-client-standin-secret\n", "secret", "add", "tailscale-oauth"); r.Exit != 0 {
		t.Fatalf("secret add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	base, lone := fx.Name(t, "rmdup"), fx.Name(t, "rmone")
	// The node lists devices from its mesh (the loop registry here), so the stale devices live there; the API stand-in only deletes.
	seed := func(h string) {
		rec := fmt.Sprintf(`{"device":"op-%s","id":"dev-%s","addr":"fd6f:7000::%x","ports":{},"pid":0,"last_seen":%q}`,
			h, h, 0xf000+len(stale), time.Now().Add(-30*24*time.Hour).UTC().Format(time.RFC3339))
		path := filepath.Join(netDir, "op-"+h+".json")
		if err := os.WriteFile(path, []byte(rec), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Remove(path) })
		stale = append(stale, h)
	}
	mu.Lock()
	for _, h := range []string{base + "-1", base + "-2", base, lone} {
		seed(h)
	}
	mu.Unlock()
	nodocker := t.TempDir()
	if err := os.WriteFile(filepath.Join(nodocker, "docker"), []byte("#!/bin/sh\necho 'permission denied while connecting to the docker socket' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"OP_RUNTIME=docker", "PATH=" + nodocker + string(os.PathListSeparator) + os.Getenv("PATH")}
	for _, c := range []struct{ arg, device string }{{"op-" + base + "-1", base + "-1"}, {lone, lone}} {
		r := ctl.OpEnv(t, env, "container", "rm", c.arg, "--destroy", "--yes")
		if r.Exit != 0 {
			t.Fatalf("container rm %s --destroy --yes: exit %d: %s%s", c.arg, r.Exit, r.Stdout, r.Stderr)
		}
		if want := "deleted tailnet device op-" + c.device + " (id dev-" + c.device + ")"; !strings.Contains(r.Stdout, want) {
			t.Fatalf("container rm %s: stdout %q lacks %q", c.arg, r.Stdout, want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"dev-" + base + "-1", "dev-" + lone}; !slices.Equal(deleted, want) {
		t.Fatalf("stand-in API saw device deletes %v, want %v", deleted, want)
	}
	if want := []string{base + "-2", base}; !slices.Equal(stale, want) {
		t.Fatalf("devices left %v, want %v", stale, want)
	}
}
