package host

// verb: container add
// owns: internal/cli/host/host_add.go, internal/hosts/

import (
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type hostDoc struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	State  string `json:"state"`
	Mounts []struct {
		Source string `json:"source"`
		Target string `json:"target"`
		Mode   string `json:"mode"`
	} `json:"mounts"`
	Writable []string `json:"writable"`
}

func showHost(t *testing.T, n *fx.Node, name string) hostDoc {
	t.Helper()
	var d hostDoc
	n.MustOpJSON(t, &d, "container", "show", name, "--json")
	return d
}

//go:embed testdata/TestContainerAddOK.golden
var testContainerAddOKGolden string

func TestContainerAddOK(t *testing.T) {
	// Not parallel: modifies the shared node's hosts.json.
	// An explicit --image reaches the driver as the up request's template (the label below) and the container is created from it, not from the node's own image.
	const image = "acme-worker:explicit"
	ctx := t.TempDir()
	if err := os.WriteFile(filepath.Join(ctx, "Dockerfile"), []byte("FROM scratch\nLABEL op.test=explicit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("docker", "build", "-t", image, ctx).CombinedOutput(); err != nil {
		t.Fatalf("docker build: %v: %s", err, out)
	}
	t.Cleanup(func() { exec.Command("docker", "rmi", "-f", image).Run() })
	name := fx.Load(t).Host(t, "--image", image)
	d := showHost(t, fx.Load(t).Node(0), name)
	if d.Name != name || d.Kind != "container" || d.State != "running" {
		t.Fatalf("container show: %+v", d)
	}
	fx.Golden(t, testContainerAddOKGolden, fx.EngineCalls(t, name), map[string]string{name: "<host>", image: "<image>"})
}
