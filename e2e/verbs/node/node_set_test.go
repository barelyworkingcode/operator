package node

// verb: node set
// owns: internal/cli/node/node_set.go, internal/cli/node/vm_status.go, internal/node/engine.go, internal/node/limits.go, internal/workers/workers.go

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type floorDoc struct {
	Isolation *struct {
		Minimum string            `json:"minimum"`
		Offers  map[string]string `json:"offers"`
	} `json:"isolation"`
	MaxWorkers *int    `json:"max_workers"`
	MemLog     *bool   `json:"mem_log"`
	WorkDir    *string `json:"work_dir"`
}

func showFloor(t *testing.T, n *fx.Node) floorDoc {
	t.Helper()
	var d floorDoc
	n.MustOpJSON(t, &d, "node", "show", "--json")
	return d
}

func TestNodeSetOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	name := fx.Name(t, "ws")
	n.MustOp(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", name)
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
		n.MustOp(t, "node", "set", "max-workers", setting.value)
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
		n.MustOp(t, "node", "set", "mem-log", value)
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
	n.MustOp(t, "node", "set", "work-dir", "~/src")
	showWorkDir(n.Home + "/src")
	// An engine op once compiled in is refused by name, and the record stays as it was.
	before := showFloor(t, n)
	if r := n.Op(t, "node", "set", "local", "--isolation", "host", "--offers", "container=docker"); r.Exit != 2 || !strings.Contains(r.Stdout+r.Stderr, `engine "docker" was removed from op; use driver:docker`) {
		t.Fatalf("node set --offers container=docker: exit %d, want 2 naming driver:docker: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if after := showFloor(t, n); !reflect.DeepEqual(after.Isolation, before.Isolation) {
		t.Fatalf("node show after the refused set: %+v, want %+v", after.Isolation, before.Isolation)
	}
	// An offered driver must be installed: a stand-in is enough for the record.
	drivers := filepath.Join(n.Home, ".op", "drivers")
	if err := os.MkdirAll(drivers, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(drivers, "cloudhv"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	n.MustOp(t, "node", "set", "local", "--isolation", "vm", "--offers", "vm=driver:cloudhv", "--json")
	if d := showFloor(t, n); d.Isolation == nil || d.Isolation.Minimum != "vm" || d.Isolation.Offers["vm"] != "driver:cloudhv" {
		t.Fatalf("node show after set: %+v, want minimum vm offering vm=driver:cloudhv", d)
	}
}
