package topic

// verb: topic done
// owns: internal/cli/topic/topic.go, internal/session/topic_handlers.go, internal/session/topic_lifecycle.go, internal/session/topic_after.go, internal/cli/host/host_retire.go, internal/session/worker_start.go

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
	if r := op1.Op(t, "send", w, "--topic", rec.ID, "hello"); r.Exit != 0 {
		t.Fatalf("send --topic: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "topic", "done", rec.ID); r.Exit != 0 {
		t.Fatalf("topic done: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := show(t, op1, rec.ID); got.Status != "done" {
		t.Fatalf("status %q", got.Status)
	}
	r := op1.Op(t, "ps", "local", "--json")
	var doc struct {
		Sessions []struct {
			Name  string `json:"name"`
			Topic string `json:"topic"`
		} `json:"sessions"`
	}
	r.JSON(t, &doc)
	for _, s := range doc.Sessions {
		if s.Name == w && s.Topic != "" {
			t.Fatalf("worker %s is still bound to %s", w, s.Topic)
		}
	}

	realDocker, _ := exec.LookPath("docker")
	shim := t.TempDir()
	optestStatusFlag := filepath.Join(shim, "optest-status-called")
	pipeShim := "#!/bin/sh\ncase \"$*\" in *\"op node pipe\"*) ;; *) exec '" + realDocker + "' \"$@\";; esac\nargs=\"$*\"\nwhile IFS= read -r l; do\n" +
		"  id=$(printf '%s' \"$l\" | sed 's/.*\"id\":\"\\([^\"]*\\)\".*/\\1/')\n  case \"$l\" in\n" +
		"  *'\"method\":\"hello\"'*) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{\"proto\":9,\"min_proto\":1,\"op_version\":\"v0.0.0\",\"commit\":\"0\",\"boot\":\"0f3a9c2e51b7d8a4\",\"os\":\"linux\",\"arch\":\"amd64\",\"path\":\"/usr/local/bin/op\",\"name\":\"\",\"caller\":{\"carrier\":\"pipe\",\"role\":\"operator\"}}}\\n' \"$id\";;\n" +
		"  *'\"method\":\"ps\"'*) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{\"sessions\":[{\"name\":\"w1\",\"state\":\"idle\"}]}}\\n' \"$id\";;\n" +
		"  *'\"method\":\"worker.status\"'*) case \"$args\" in *dirty*) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{\"files\":1,\"checked\":true,\"unmerged\":\"deadbeef\"}}\\n' \"$id\";; *optest*) : >'" + optestStatusFlag + "'; printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{\"files\":0,\"checked\":true}}\\n' \"$id\";; *) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{\"files\":0,\"checked\":true}}\\n' \"$id\";; esac;;\n" +
		"  *'\"method\":\"node.down\"'*) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{\"ok\":true}}\\n' \"$id\";;\n" +
		"  *) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{}}\\n' \"$id\";; esac\ndone\n"
	_ = os.WriteFile(filepath.Join(shim, "docker"), []byte(pipeShim), 0o755)
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin(), fx.Env("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH")), fx.Env("OP_RUNTIME", "docker"))
	if r := n.Op(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(n.Home, "chief")); r.Exit != 0 {
		t.Fatalf("chief set: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	state := filepath.Join(n.Home, ".op")
	idBytes, _ := os.ReadFile(filepath.Join(state, "authz", "node.id"))
	nodeID := strings.TrimSpace(string(idBytes))
	dockerHas := func(name string) bool { return exec.Command("docker", "container", "inspect", name).Run() == nil }
	seedRunning := func(name string, labels ...string) {
		args := []string{"create", "--name", name}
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
	writeRow := func(name, topicID string) {
		p := filepath.Join(state, "hosts.json")
		var doc struct{ Hosts []any }
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &doc)
		}
		doc.Hosts = append(doc.Hosts, map[string]any{"name": name, "kind": "container", "container": map[string]any{
			"template": "worker", "image": "op-worker:abc", "lifetime": "persistent", "worker": true, "project": "p", "topic": topicID, "runtime": "docker",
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
		seedRunning(cRowless, "com.barelyworkingcode.op.node-id="+nodeID, "com.barelyworkingcode.op.topic="+tr.ID)
		seedRunning(cOptest, "com.barelyworkingcode.op.node-id="+nodeID, "com.barelyworkingcode.op.topic="+tr.ID, "com.barelyworkingcode.op.test-run=1")
		if r := n.Op(t, "topic", "done", tr.ID); r.Exit != 0 {
			t.Fatalf("topic done clean_reap: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		if got := show(t, n, tr.ID); got.Status != "done" || dockerHas(c) || hostsHas(c) || dockerHas(cRowless) || dockerHas(cOptest) {
			t.Fatalf("clean_reap: status=%q ctr=%v row=%v rowless=%v optest=%v", got.Status, dockerHas(c), hostsHas(c), dockerHas(cRowless), dockerHas(cOptest))
		}
		if _, err := os.Stat(optestStatusFlag); !os.IsNotExist(err) {
			t.Fatalf("worker.status was called on com.barelyworkingcode.op.test-run box")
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
		if r := n.Op(t, "topic", "done", tr.ID, "--force"); r.Exit != 0 {
			t.Fatalf("topic done --force: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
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
	if r := a.Op(t, "start", x.Name, "claude", "--dir", t.TempDir(), "--name", w, "--topic", rec.ID); r.Exit != 0 {
		t.Fatalf("start on x --topic: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := x.Op(t, "node", "down"); r.Exit != 0 {
		t.Fatalf("node down on x: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	return rec
}

func pendingOf(t *testing.T, n *fx.Node, id string) []string {
	t.Helper()
	r := n.Op(t, "topic", "show", id, "--json")
	if r.Exit != 0 {
		t.Fatalf("topic show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d struct {
		PendingReap []string `json:"pending_reap"`
	}
	r.JSON(t, &d)
	return d.PendingReap
}

// evidence: a topic closed with its container host offline asked the owner to run op container rm.
func TestTopicDonePendingReap(t *testing.T) {
	f := fx.Load(t)
	a := f.Node(0)
	x := f.StartNode(t, "op4")
	rec := pendingTopic(t, a, x)

	r := a.Op(t, "topic", "done", rec.ID, "--json")
	if r.Exit != 0 || r.Stderr != "" {
		t.Fatalf("topic done with x offline: exit %d, want 0 and stderr empty: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d struct {
		PendingReap []string `json:"pending_reap"`
	}
	r.JSON(t, &d)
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
	if r := x.Op(t, "node", "up"); r.Exit != 0 {
		t.Fatalf("node up on x: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	fx.Eventually(t, 30*time.Second, func() bool {
		a.Op(t, "node", "jobs", "run", "reap")
		return len(pendingOf(t, a, rec.ID)) == 0
	})
}
