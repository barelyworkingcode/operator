package host

// verb: container rm
// owns: internal/cli/host/host_rm.go

import (
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	r := n.MustOpJSON(t, &d, "container", "add", "container", name, "--json")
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
	t.Run("worker", func(t *testing.T) {
		// A worker container row goes with no owner ask for the root chief and its topic's PM; a worker is refused.
		var topic struct {
			ID   string `json:"id"`
			Lead string `json:"lead"`
		}
		n.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "rmw"), "--json")
		t.Cleanup(func() { n.Op(t, "topic", "done", topic.ID) })
		w := fx.Name(t, "rmws")
		n.MustOp(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", w)
		t.Cleanup(func() { n.Op(t, "kill", w) })
		for _, s := range []string{"chief", topic.Lead, w} {
			n.WaitState(t, s, "idle")
		}
		for _, c := range []struct {
			caller, topic string
			exit, show    int
		}{{w, "", 13, 0}, {"chief", "", 0, 3}, {topic.Lead, topic.ID, 0, 3}} {
			row := seedWorkerRow(t, n, c.topic)
			if r := n.AsWorker(t, c.caller, "container", "rm", row, "--destroy", "--yes"); r.Exit != c.exit {
				t.Fatalf("%s: container rm %s --destroy: exit %d, want %d: %s%s", c.caller, row, r.Exit, c.exit, r.Stdout, r.Stderr)
			}
			if r := n.Op(t, "container", "show", row); r.Exit != c.show {
				t.Fatalf("%s: container show %s after rm: exit %d, want %d: %s%s", c.caller, row, r.Exit, c.show, r.Stdout, r.Stderr)
			}
		}
	})
	t.Run("legacy row", func(t *testing.T) {
		// A row from before drivers names an engine op no longer has: other verbs refuse it, and rm drops the row.
		row := seedRow(t, n, "", "")
		if r := n.Op(t, "node", "ls"); r.Exit != 0 || !strings.Contains(r.Stdout, row) {
			t.Fatalf("node ls with the legacy row: exit %d, want 0 listing %s: %s%s", r.Exit, row, r.Stdout, r.Stderr)
		}
		if r := n.Op(t, "container", "up", row); r.Exit != 1 || !strings.Contains(r.Stdout+r.Stderr, "removed from op") {
			t.Fatalf("container up %s: exit %d, want 1 naming the removed engine: %s%s", row, r.Exit, r.Stdout, r.Stderr)
		}
		r := n.MustOp(t, "container", "rm", row)
		if want := "removed host " + row + "; its docker container and volumes were left as they are"; !strings.Contains(r.Stdout, want) {
			t.Fatalf("container rm %s: stdout %q lacks %q", row, r.Stdout, want)
		}
		if r := n.Op(t, "container", "show", row); r.Exit != 3 {
			t.Fatalf("container show %s after rm: exit %d, want 3: %s%s", row, r.Exit, r.Stdout, r.Stderr)
		}
	})
	fx.Golden(t, testContainerRmOKGolden, fx.EngineCalls(t, name), map[string]string{name: "<host>"})
}

// seedWorkerRow adds a worker container row of topic to n's hosts.json, with no container behind it, and returns its name.
func seedWorkerRow(t *testing.T, n *fx.Node, topic string) string {
	t.Helper()
	return seedRow(t, n, topic, "driver:docker")
}

// seedRow is seedWorkerRow with the row's runtime named; "" is a row written before drivers, which op no longer runs.
func seedRow(t *testing.T, n *fx.Node, topic, runtime string) string {
	t.Helper()
	name := fx.Name(t, "rmwk")
	p := filepath.Join(n.Home, ".op", "hosts.json")
	doc := map[string]any{}
	if b, err := os.ReadFile(p); err == nil {
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
	}
	rows, _ := doc["hosts"].([]any)
	doc["hosts"] = append(rows, map[string]any{"name": name, "kind": "container", "container": map[string]any{
		"image": "op-worker:abc", "lifetime": "persistent", "worker": true, "topic": topic, "runtime": runtime,
	}})
	b, _ := json.Marshal(doc)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Op(t, "container", "rm", name, "--destroy", "--yes") })
	return name
}
