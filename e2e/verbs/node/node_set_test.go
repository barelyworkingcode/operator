package node

// verb: node set
// owns: internal/cli/node/node_set.go, internal/cli/node/vm_status.go, internal/node/engine.go, internal/node/limits.go, internal/workers/workers.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type floorDoc struct {
	Isolation *struct {
		Minimum string            `json:"minimum"`
		Offers  map[string]string `json:"offers"`
		Nested  bool              `json:"nested"`
	} `json:"isolation"`
	MaxWorkers *int    `json:"max_workers"`
	MemLog     *bool   `json:"mem_log"`
	WorkDir    *string `json:"work_dir"`
}

func showFloor(t *testing.T, n *fx.Node) floorDoc {
	t.Helper()
	r := n.Op(t, "node", "show", "--json")
	if r.Exit != 0 {
		t.Fatalf("node show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d floorDoc
	r.JSON(t, &d)
	return d
}

func TestNodeSetOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	name := fx.Name(t, "ws")
	if r := n.Op(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", name); r.Exit != 0 {
		t.Fatalf("start %s: exit %d: %s%s", name, r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "kill", name) })
	n.WaitState(t, name, "idle")
	showLimit := func(want int) {
		t.Helper()
		got := showFloor(t, n).MaxWorkers
		if got == nil {
			t.Fatal("node show is missing max_workers")
		}
		if *got != want {
			t.Fatalf("node show max_workers: got %d, want %d", *got, want)
		}
	}
	showLimit(0)
	for _, setting := range []struct {
		value string
		want  int
	}{{"3", 3}, {"off", 0}} {
		if r := n.Op(t, "node", "set", "max-workers", setting.value); r.Exit != 0 {
			t.Fatalf("node set max-workers %s: exit %d: %s", setting.value, r.Exit, r.Stderr)
		}
		showLimit(setting.want)
	}
	showMemLog := func(want bool) {
		t.Helper()
		if got := showFloor(t, n).MemLog; got == nil || *got != want {
			t.Fatalf("node show mem_log: got %v, want %v", got, want)
		}
	}
	showMemLog(false)
	for _, value := range []string{"on", "off"} {
		if r := n.Op(t, "node", "set", "mem-log", value); r.Exit != 0 {
			t.Fatalf("node set mem-log %s: exit %d: %s", value, r.Exit, r.Stderr)
		}
		showMemLog(value == "on")
	}
	if r := n.AsWorker(t, name, "node", "set", "max-workers", "1"); r.Exit != 13 {
		t.Fatalf("worker set max-workers: exit %d, want 13: %s", r.Exit, r.Stderr)
	}
	showWorkDir := func(want string) {
		t.Helper()
		if got := showFloor(t, n).WorkDir; got == nil || *got != want {
			t.Fatalf("node show work_dir: got %v, want %q", got, want)
		}
	}
	showWorkDir(n.Home + "/op")
	if r := n.Op(t, "node", "set", "work-dir", "~/src"); r.Exit != 0 {
		t.Fatalf("node set work-dir ~/src: exit %d: %s", r.Exit, r.Stderr)
	}
	showWorkDir(n.Home + "/src")
	if r := n.Op(t, "node", "set", "local", "--isolation", "vm", "--offers", "vm=cloudhv", "--json"); r.Exit != 0 {
		t.Fatalf("node set local --isolation vm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if d := showFloor(t, n); d.Isolation == nil || d.Isolation.Minimum != "vm" || d.Isolation.Offers["vm"] != "cloudhv" {
		t.Fatalf("node show after set: %+v, want minimum vm offering vm=cloudhv", d)
	} else if d.Isolation.Nested {
		t.Fatalf("node show after set: nested is on, want off by default")
	}
	for _, on := range []bool{true, false} {
		v := map[bool]string{true: "on", false: "off"}[on]
		if r := n.Op(t, "node", "set", "local", "--nested", v, "--json"); r.Exit != 0 {
			t.Fatalf("node set local --nested %s: exit %d: %s%s", v, r.Exit, r.Stdout, r.Stderr)
		}
		if d := showFloor(t, n); d.Isolation == nil || d.Isolation.Nested != on || d.Isolation.Minimum != "vm" || d.Isolation.Offers["vm"] != "cloudhv" {
			t.Fatalf("node show after --nested %s: %+v, want nested %v with minimum vm offering vm=cloudhv", v, d, on)
		}
	}
}
