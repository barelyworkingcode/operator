package host

// verb: container add
// owns: internal/cli/host/host_add.go, internal/hosts/

import (
	_ "embed"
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
	r := n.Op(t, "container", "show", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("container show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d hostDoc
	r.JSON(t, &d)
	return d
}

//go:embed testdata/TestContainerAddOK.golden
var testContainerAddOKGolden string

func TestContainerAddOK(t *testing.T) {
	// Not parallel: op writes hosts.json with no lock, so two host adds at once lose one.
	name := fx.Load(t).Host(t)
	d := showHost(t, fx.Load(t).Node(0), name)
	if d.Name != name || d.Kind != "container" || d.State != "stopped" {
		t.Fatalf("container show: %+v", d)
	}
	fx.Golden(t, testContainerAddOKGolden, fx.EngineCalls(t, name), map[string]string{name: "<host>", fx.Template(t): "<tmpl>"})
}
