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
	var d hostDoc
	n.MustOpJSON(t, &d, "container", "show", name, "--json")
	return d
}

//go:embed testdata/TestContainerAddOK.golden
var testContainerAddOKGolden string

func TestContainerAddOK(t *testing.T) {
	// Not parallel: modifies the shared node's hosts.json.
	name := fx.Load(t).Host(t)
	d := showHost(t, fx.Load(t).Node(0), name)
	if d.Name != name || d.Kind != "container" || d.State != "stopped" {
		t.Fatalf("container show: %+v", d)
	}
	fx.Golden(t, testContainerAddOKGolden, fx.EngineCalls(t, name), map[string]string{name: "<host>", fx.Template(t): "<tmpl>"})
}
