package host

// verb: container ls
// owns: internal/cli/host/host.go, internal/cli/host/run_service.go

import (
	"encoding/json"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestContainerLsOK(t *testing.T) {
	// Not parallel: adding and removing the host updates op2's shared hosts.json.
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	template := fx.Template(t)
	fx.Eventually(t, 30*time.Second, func() bool {
		r := op2.Op(t, "template", "show", template, "--json")
		var doc struct {
			Built bool `json:"built"`
		}
		return r.Exit == 0 && json.Unmarshal([]byte(r.Stdout), &doc) == nil && doc.Built
	})
	w := f.HostName(t)
	if r := op2.Op(t, "container", "add", "container", w, "--template", template); r.Exit != 0 {
		t.Fatalf("container add on %s: exit %d: %s%s", op2.Name, r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op2.Op(t, "container", "rm", w, "--destroy", "--yes") })

	type hostList struct {
		Hosts []struct {
			Name string `json:"name"`
		} `json:"hosts"`
	}
	r := op1.Op(t, "container", "ls", "--json")
	if r.Exit != 0 {
		t.Fatalf("container ls on %s: exit %d: %s%s", op1.Name, r.Exit, r.Stdout, r.Stderr)
	}
	var all struct {
		Nodes []struct {
			Node   string   `json:"node"`
			State  string   `json:"state"`
			Result hostList `json:"result"`
		} `json:"nodes"`
	}
	r.JSON(t, &all)
	hasHost := func(list hostList) bool {
		for _, h := range list.Hosts {
			if h.Name == w {
				return true
			}
		}
		return false
	}
	found := false
	for _, leg := range all.Nodes {
		if leg.Node == op2.Name && leg.State == "ok" && hasHost(leg.Result) {
			found = true
		}
	}
	if !found {
		t.Fatalf("container ls on %s does not list %s under %s: %s", op1.Name, w, op2.Name, r.Stdout)
	}
	for _, verb := range []string{"show", "rm"} {
		if r := op1.Op(t, "container", verb, w); r.Exit != 0 {
			t.Fatalf("container %s on %s: exit %d: %s%s", verb, op1.Name, r.Exit, r.Stdout, r.Stderr)
		}
	}
	r = op2.Op(t, "container", "ls", "--json")
	if r.Exit != 0 {
		t.Fatalf("container ls on %s after rm: exit %d: %s%s", op2.Name, r.Exit, r.Stdout, r.Stderr)
	}
	var local hostList
	r.JSON(t, &local)
	if hasHost(local) {
		t.Fatalf("container ls on %s still lists %s after rm: %s", op2.Name, w, r.Stdout)
	}
	if r := op1.Op(t, "container", "show", "NoSuch"); r.Exit != 3 {
		t.Fatalf("container show NoSuch on %s: exit %d: %s%s", op1.Name, r.Exit, r.Stdout, r.Stderr)
	}
}
