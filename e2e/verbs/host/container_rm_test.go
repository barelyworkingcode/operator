package host

// verb: container rm
// owns: internal/cli/host/host_rm.go

import (
	_ "embed"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

//go:embed testdata/TestContainerRmOK.golden
var testContainerRmOKGolden string

func TestContainerRmOK(t *testing.T) {
	// Not parallel: modifies the shared node's hosts.json.
	f := fx.Load(t)
	n := f.Node(0)
	name := f.Host(t)
	n.MustOp(t, "container", "rm", name)
	if r := n.Op(t, "container", "show", name); r.Exit != 3 {
		t.Fatalf("container show after rm: exit %d, want 3: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	// op keeps the volumes: the same name adds again and reuses the work volume.
	var d struct {
		VolumeReused bool `json:"volume_reused"`
	}
	r := n.MustOpJSON(t, &d, "container", "add", "container", name, "--template", fx.Template(t), "--json")
	if !d.VolumeReused {
		t.Fatalf("volume_reused false: %s", r.Stdout)
	}
	t.Run("chief", func(t *testing.T) {
		n.WaitState(t, "chief", "idle")
		p := n.AsSessionStart(t, "chief", "container", "rm", name, "--destroy", "--yes")
		id := n.WaitAsk(t, "chief", "op container rm")
		n.MustOp(t, "owner", "approve", id)
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("the chief's host rm --destroy after the owner's yes: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		if r := n.Op(t, "container", "show", name); r.Exit != 3 {
			t.Fatalf("container show after destroy: exit %d, want 3: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	})
	fx.Golden(t, testContainerRmOKGolden, fx.EngineCalls(t, name), map[string]string{name: "<host>", fx.Template(t): "<tmpl>"})
}
