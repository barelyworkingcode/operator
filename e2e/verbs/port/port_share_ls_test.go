package port

// verb: port share ls
// owns: internal/cli/port/, internal/portmap/

import "testing"

func TestPortShareLsOK(t *testing.T) {
	t.Parallel()
	r := newShareRig(t, "port-share-ls")
	r.define()
	found := false
	for _, got := range r.ls() {
		if got.Name == r.name() && got.Enabled && got.Source.Node == r.src && got.Source.Port == r.y && got.LocalPort == r.x {
			found = true
		}
	}
	if !found {
		t.Fatalf("port share ls does not list the defined rule: %+v", r.ls())
	}
}
