package topic

// verb: topic done
// owns: internal/cli/topic/topic.go, internal/session/topic_handlers.go, internal/session/topic_lifecycle.go, internal/session/topic_log.go, internal/cli/host/host_retire.go, internal/session/worker_start.go

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestTopicDoneOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	rec := newTopic(t, op1, fx.Name(t, "topic"))
	w := op1.Session(t)
	op1.MustOp(t, "send", w, "--topic", rec.ID, "hello")
	op1.MustOp(t, "topic", "done", rec.ID)
	tail := rec.ID[len(rec.ID)-6:]
	if got := show(t, op1, tail); got.ID != rec.ID || got.Status != "done" {
		t.Fatalf("show %s: id=%q status=%q, want %q done", tail, got.ID, got.Status, rec.ID)
	}
	if s, ok := op1.Ps(t, w); ok && s.Topic != "" {
		t.Fatalf("worker %s is still bound to %s", w, s.Topic)
	}

	optestStatusFlag := filepath.Join(t.TempDir(), "optest-status-called")
	shim := fx.PipeShim(t, "",
		fx.PipeMethod("ps", `{"sessions":[{"name":"w1","state":"idle"}]}`),
		fx.PipeCase(`*'"method":"worker.status"'*) nm=$args; case "$args" in *" -- "*) cid=$(printf %s "$args" | sed 's/.* -- \([^ ]*\) .*/\1/'); nm=$(docker inspect "$cid" 2>/dev/null | tr -d '\n ' | sed 's/.*"Name":"\([^"]*\)".*/\1/');; esac; case "$nm" in *dirty*) printf '{"id":"%s","type":"response","result":{"files":1,"checked":true,"unmerged":"deadbeef"}}\n' "$id";; *optest*) : >'`+optestStatusFlag+`'; printf '{"id":"%s","type":"response","result":{"files":0,"checked":true}}\n' "$id";; *) printf '{"id":"%s","type":"response","result":{"files":0,"checked":true}}\n' "$id";; esac;;`),
		fx.PipeMethod("node.down", `{"ok":true}`),
	)
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin(), fx.Env("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH")))
	n.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(n.Home, "chief"))
	state := filepath.Join(n.Home, ".op")
	idBytes, _ := os.ReadFile(filepath.Join(state, "authz", "node.id"))
	nodeID := strings.TrimSpace(string(idBytes))
	dockerHas := func(name string) bool { return exec.Command("docker", "container", "inspect", name).Run() == nil }
	seedRunning := func(name string, labels ...string) {
		args := []string{"create", "--name", name, "--label", "com.barelyworkingcode.op.driver=docker"}
		for _, l := range labels {
			args = append(args, "--label", l)
		}
		for _, a := range [][]string{append(args, "op-worker:abc", "/usr/local/bin/op", "node", "up", "--foreground"), {"start", name}} {
			if out, err := exec.Command("docker", a...).CombinedOutput(); err != nil {
				t.Fatalf("docker %v: %v: %s", a, err, out)
			}
		}
		t.Cleanup(func() { exec.Command("docker", "rm", "-f", name).Run() })
	}
	writeRow := func(name, topicID string, mounts ...any) {
		p := filepath.Join(state, "hosts.json")
		var doc struct{ Hosts []any }
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &doc)
		}
		doc.Hosts = append(doc.Hosts, map[string]any{"name": name, "kind": "container", "container": map[string]any{
			"template": "worker", "image": "op-worker:abc", "lifetime": "persistent", "worker": true, "project": "p", "topic": topicID, "runtime": "driver:docker", "mounts": mounts,
		}})
		b, _ := json.Marshal(doc)
		_ = os.WriteFile(p, b, 0o600)
	}
	hostsHas := func(name string) bool {
		b, err := os.ReadFile(filepath.Join(state, "hosts.json"))
		return err == nil && strings.Contains(string(b), `"`+name+`"`)
	}

	t.Run("clean_reap", func(t *testing.T) {
		tr := newTopic(t, n, fx.Name(t, "tclean"))
		c, cRowless, cOptest := fx.Name(t, "clean"), fx.Name(t, "rowless"), fx.Name(t, "optest")
		seedRunning(c, "com.barelyworkingcode.op.node-id="+nodeID, "com.barelyworkingcode.op.project=p", "com.barelyworkingcode.op.topic="+tr.ID)
		writeRow(c, tr.ID)
		seedRunning(cRowless, "com.barelyworkingcode.op.node-id="+nodeID, "com.barelyworkingcode.op.project=p", "com.barelyworkingcode.op.topic="+tr.ID)
		seedRunning(cOptest, "com.barelyworkingcode.op.node-id="+nodeID, "com.barelyworkingcode.op.project=p", "com.barelyworkingcode.op.topic="+tr.ID, "com.barelyworkingcode.op.test-run=1")
		n.MustOp(t, "topic", "done", tr.ID)
		if got := show(t, n, tr.ID); got.Status != "done" || dockerHas(c) || hostsHas(c) || dockerHas(cRowless) || dockerHas(cOptest) {
			t.Fatalf("clean_reap: status=%q ctr=%v row=%v rowless=%v optest=%v", got.Status, dockerHas(c), hostsHas(c), dockerHas(cRowless), dockerHas(cOptest))
		}
		if _, err := os.Stat(optestStatusFlag); !os.IsNotExist(err) {
			t.Fatalf("worker.status was called on com.barelyworkingcode.op.test-run box")
		}
	})
	t.Run("dirty_mounted", func(t *testing.T) {
		// A mounted folder is the owner's own: its unsaved work does not hold the worker, and stays in the folder.
		tr, c, file := newTopic(t, n, fx.Name(t, "tmnt")), fx.Name(t, "dirtymnt"), filepath.Join(t.TempDir(), "notes.txt")
		if err := os.WriteFile(file, []byte("draft"), 0o600); err != nil {
			t.Fatal(err)
		}
		seedRunning(c, "com.barelyworkingcode.op.node-id="+nodeID, "com.barelyworkingcode.op.project=p", "com.barelyworkingcode.op.topic="+tr.ID)
		writeRow(c, tr.ID, map[string]any{"source": filepath.Dir(file), "target": "/work", "mode": "rw"})
		n.MustOp(t, "topic", "done", tr.ID)
		_, archived := os.Stat(filepath.Join(state, "kept-work"))
		if b, _ := os.ReadFile(file); string(b) != "draft" || dockerHas(c) || hostsHas(c) || !os.IsNotExist(archived) {
			t.Fatalf("mounted worker after topic done: file %q ctr=%v row=%v kept-work: %v", b, dockerHas(c), hostsHas(c), archived)
		}
	})
	t.Run("dirty_and_force", func(t *testing.T) {
		tr, c := newTopic(t, n, fx.Name(t, "tdirty")), fx.Name(t, "dirty")
		seedRunning(c, "com.barelyworkingcode.op.node-id="+nodeID, "com.barelyworkingcode.op.project=p", "com.barelyworkingcode.op.topic="+tr.ID)
		writeRow(c, tr.ID)
		if r := n.Op(t, "topic", "done", tr.ID); r.Exit == 0 || !strings.Contains(r.Stderr, c) || !strings.Contains(r.Stderr, "unmerged") || !strings.Contains(r.Stderr, "--force") {
			t.Fatalf("dirty topic done: exit %d stderr=%q", r.Exit, r.Stderr)
		}
		if got := show(t, n, tr.ID); got.Status != "open" || !dockerHas(c) || !hostsHas(c) {
			t.Fatalf("after dirty close: status=%q ctr=%v row=%v", got.Status, dockerHas(c), hostsHas(c))
		}
		n.MustOp(t, "topic", "done", tr.ID, "--force")
		if got := show(t, n, tr.ID); got.Status != "done" || dockerHas(c) || hostsHas(c) {
			t.Fatalf("after --force: status=%q ctr=%v row=%v", got.Status, dockerHas(c), hostsHas(c))
		}
	})
}

// pendingTopic opens a topic on a, binds a worker on x to it, and takes x down.
func pendingTopic(t *testing.T, a, x *fx.Node) record {
	t.Helper()
	rec := newTopic(t, a, fx.Name(t, "topic"))
	w := fx.Name(t, "w")
	a.MustOp(t, "start", x.Name, "claude", "--dir", t.TempDir(), "--name", w, "--topic", rec.ID)
	x.MustOp(t, "node", "down")
	return rec
}

func pendingOf(t *testing.T, n *fx.Node, id string) []string {
	t.Helper()
	var d struct {
		PendingReap []string `json:"pending_reap"`
	}
	n.MustOpJSON(t, &d, "topic", "show", id, "--json")
	return d.PendingReap
}

// evidence: a topic closed with its container host offline asked the owner to run op container rm.
func TestTopicDonePendingReap(t *testing.T) {
	f := fx.Load(t)
	a := f.Node(0)
	x := f.StartNode(t, "op4")
	rec := pendingTopic(t, a, x)

	var d struct {
		PendingReap []string `json:"pending_reap"`
	}
	r := a.MustOpJSON(t, &d, "topic", "done", rec.ID, "--json")
	if r.Stderr != "" {
		t.Fatalf("topic done with x offline: want stderr empty: %s%s", r.Stdout, r.Stderr)
	}
	if len(d.PendingReap) != 1 || !strings.Contains(d.PendingReap[0], x.Name) {
		t.Fatalf("done pending_reap %v, want [%s]", d.PendingReap, x.Name)
	}
	if got := show(t, a, rec.ID); got.Status != "done" {
		t.Fatalf("status %q, want done", got.Status)
	}
	if p := pendingOf(t, a, rec.ID); len(p) != 1 {
		t.Fatalf("show pending_reap %v, want one entry", p)
	}

	// x returns: the retry removes the container and clears the entry.
	x.MustOp(t, "node", "up")
	fx.Eventually(t, 30*time.Second, func() bool {
		a.Op(t, "node", "jobs", "run", "reap")
		return len(pendingOf(t, a, rec.ID)) == 0
	})
}
