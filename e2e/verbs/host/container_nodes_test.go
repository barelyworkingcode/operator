package host

// verb: container ls
// owns: internal/cli/host/host.go, internal/cli/host/run_service.go

import (
	"encoding/json"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestContainerLsOK(t *testing.T) {
	// Not parallel: adding and removing the host updates op2's shared hosts.json.
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	w := f.HostName(t)
	op2.MustOp(t, "container", "add", "container", w)
	t.Cleanup(func() { op2.Op(t, "container", "rm", w, "--destroy", "--yes") })

	type hostList struct {
		Hosts []struct {
			Name string `json:"name"`
		} `json:"hosts"`
	}
	var all struct {
		Nodes []struct {
			Node   string   `json:"node"`
			State  string   `json:"state"`
			Result hostList `json:"result"`
		} `json:"nodes"`
	}
	r := op1.MustOpJSON(t, &all, "container", "ls", "--json")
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
	var raw struct {
		Nodes []struct {
			Node   string `json:"node"`
			Result struct {
				Hosts []map[string]any `json:"hosts"`
			} `json:"result"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(r.Stdout), &raw); err != nil {
		t.Fatal(err)
	}
	for _, leg := range raw.Nodes {
		for _, h := range leg.Result.Hosts {
			if h["name"] != w {
				continue
			}
			for _, k := range []string{"template", "revision"} {
				if v, ok := h[k]; ok {
					t.Fatalf("container ls row for %s has retired key %s=%v", w, k, v)
				}
			}
		}
	}
	if txt := op1.MustOp(t, "container", "ls"); !strings.Contains(txt.Stdout, op2.Name+"  "+w+"\n") {
		t.Fatalf("container ls text has no two-column line %q: %s", op2.Name+"  "+w, txt.Stdout)
	}
	for _, verb := range []string{"show", "rm"} {
		op1.MustOp(t, "container", verb, w)
	}
	var local hostList
	r = op2.MustOpJSON(t, &local, "container", "ls", "--json")
	if hasHost(local) {
		t.Fatalf("container ls on %s still lists %s after rm: %s", op2.Name, w, r.Stdout)
	}
	// A worker row on a peer goes from the chief node with no owner ask, for the root chief and its topic's PM.
	var topic struct {
		ID   string `json:"id"`
		Lead string `json:"lead"`
	}
	op1.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "lsw"), "--json")
	t.Cleanup(func() { op1.Op(t, "topic", "done", topic.ID) })
	for _, c := range []struct{ caller, topic string }{{"chief", ""}, {topic.Lead, topic.ID}} {
		op1.WaitState(t, c.caller, "idle")
		row := seedWorkerRow(t, op2, c.topic)
		if r := op1.AsWorker(t, c.caller, "container", "rm", row, "--destroy", "--yes"); r.Exit != 0 {
			t.Fatalf("%s on %s: container rm %s --destroy: exit %d, want 0: %s%s", c.caller, op1.Name, row, r.Exit, r.Stdout, r.Stderr)
		}
		if r := op2.Op(t, "container", "show", row); r.Exit != 3 {
			t.Fatalf("container show %s on %s after rm: exit %d, want 3: %s%s", row, op2.Name, r.Exit, r.Stdout, r.Stderr)
		}
	}
	if r := op1.Op(t, "container", "show", "NoSuch"); r.Exit != 3 {
		t.Fatalf("container show NoSuch on %s: exit %d: %s%s", op1.Name, r.Exit, r.Stdout, r.Stderr)
	}
}
