//go:build kvm

package host

// verb: container up
// owns: internal/container/docker/docker.go, internal/container/engine/engine.go

import (
	"os/exec"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// TestRealDockerOK runs op against a real docker daemon end to end: build a bare template,
// create and start a container host, exec inside it, stop it, and remove container, volumes and image.
// evidence: real-engine pass proving op drives dockerd end to end.
func TestRealDockerOK(t *testing.T) {
	f := fx.Load(t)
	n := f.Node(0)
	tmpl := fx.Name(t, "optest-"+f.Run)
	host := fx.Name(t, "optest-"+f.Run)
	t.Cleanup(func() { n.Op(t, "template", "destroy", tmpl) })
	t.Cleanup(func() { n.Op(t, "container", "rm", host, "--destroy", "--yes") })
	n.MustOp(t, "template", "create", tmpl)
	n.MustOp(t, "template", "build", tmpl)
	n.MustOp(t, "container", "add", "container", host, "--template", tmpl)
	n.MustOp(t, "container", "up", host)
	if r := n.MustOp(t, "container", "shell", host, "--", "id", "-u"); strings.TrimSpace(r.Stdout) != "1000" {
		t.Fatalf("container shell id -u: stdout %q, want 1000: %s", r.Stdout, r.Stderr)
	}
	n.MustOp(t, "container", "down", host)
	n.MustOp(t, "container", "rm", host, "--destroy", "--yes")
	if err := exec.Command("docker", "inspect", host).Run(); err == nil {
		t.Fatalf("container %s still exists after rm --destroy", host)
	}
	n.MustOp(t, "template", "destroy", tmpl)
}
