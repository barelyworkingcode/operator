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
	if r := n.Op(t, "template", "create", tmpl); r.Exit != 0 {
		t.Fatalf("template create: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "template", "build", tmpl); r.Exit != 0 {
		t.Fatalf("template build: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "container", "add", "container", host, "--template", tmpl); r.Exit != 0 {
		t.Fatalf("container add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "container", "up", host); r.Exit != 0 {
		t.Fatalf("container up: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "container", "shell", host, "--", "id", "-u"); r.Exit != 0 || strings.TrimSpace(r.Stdout) != "1000" {
		t.Fatalf("container shell id -u: exit %d, stdout %q, want 1000: %s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "container", "down", host); r.Exit != 0 {
		t.Fatalf("container down: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "container", "rm", host, "--destroy", "--yes"); r.Exit != 0 {
		t.Fatalf("container rm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if err := exec.Command("docker", "inspect", host).Run(); err == nil {
		t.Fatalf("container %s still exists after rm --destroy", host)
	}
	if r := n.Op(t, "template", "destroy", tmpl); r.Exit != 0 {
		t.Fatalf("template destroy: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}
