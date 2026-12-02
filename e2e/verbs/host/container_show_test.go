package host

// verb: container show
// owns: internal/cli/host/host.go

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// stubHost starts a node on a docker stand-in and writes a container host row with the given mounts into its hosts.json.
func stubHost(t *testing.T, f *fx.Fixture, mounts []any) (*fx.Node, string) {
	t.Helper()
	n := f.StartNode(t, "op4", fx.NoJoin(), fx.DockerStub(t))
	name := fx.Name(t, "h")
	row := map[string]any{"name": name, "kind": "container", "container": map[string]any{
		"template": "worker", "image": "stand-in", "lifetime": "persistent", "runtime": "docker", "mounts": mounts,
	}}
	b, _ := json.Marshal(map[string]any{"hosts": []any{row}})
	if err := os.WriteFile(filepath.Join(n.Home, ".op", "hosts.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return n, name
}

func TestContainerShowOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	n, name := stubHost(t, f, []any{map[string]any{"source": "/tmp", "target": "/data", "mode": "rw"}})
	r := n.Op(t, "container", "show", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d map[string]any
	r.JSON(t, &d)
	for k, want := range map[string]string{"mounts": "/data", "writable": "/data"} {
		if !strings.Contains(fmt.Sprint(d[k]), want) {
			t.Fatalf("%s does not list %s: %s", k, want, r.Stdout)
		}
	}
}
