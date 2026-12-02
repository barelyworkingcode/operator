package topic

// verb: topic done
// owns: internal/cli/host/host_retire.go, internal/session/topic_reap.go, internal/session/topic_lifecycle.go

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// evidence: a topic closed with its worker's container host stopped on this node still printed pending: for that host.
func TestTopicDoneStoppedContainerHost(t *testing.T) {
	f := fx.Load(t)
	n := f.StartNode(t, "op4", fx.DockerStub(t))
	if r := n.Op(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(n.Home, "chief")); r.Exit != 0 {
		t.Fatalf("chief set: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	rec := newTopic(t, n, fx.Name(t, "topic"))
	h, sess := fx.Name(t, "ch"), fx.Name(t, "w")

	state := filepath.Join(n.Home, ".op")
	hosts := map[string]any{"hosts": []any{map[string]any{"name": h, "kind": "container", "container": map[string]any{
		"template": "worker", "image": "stand-in", "lifetime": "persistent", "worker": true, "topic": rec.ID, "runtime": "docker",
	}}}}
	b, _ := json.Marshal(hosts)
	if err := os.WriteFile(filepath.Join(state, "hosts.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	tp := filepath.Join(state, "topics", rec.ID, "topic.json")
	raw, err := os.ReadFile(tp)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	peer, rh := f.StartNode(t, "op4", fx.DockerStub(t)), fx.Name(t, "rh")
	pb, _ := json.Marshal(map[string]any{"hosts": []any{map[string]any{"name": rh, "kind": "container", "container": map[string]any{"template": "worker", "image": "stand-in", "lifetime": "persistent", "worker": true, "topic": rec.ID, "runtime": "docker"}}}})
	_ = os.WriteFile(filepath.Join(peer.Home, ".op", "hosts.json"), pb, 0o600)
	pwPath := filepath.Join(state, "peer-workers.json")
	pwb, _ := json.Marshal(map[string]any{rh: map[string]any{"host": rh, "node": peer.Name, "name": rh, "runtime": "docker"}})
	_ = os.WriteFile(pwPath, pwb, 0o600)
	doc["participants"] = []any{map[string]any{"session": h + "/" + sess, "harness": "claude"}, map[string]any{"session": peer.Name + "/" + fx.Name(t, "rw"), "harness": "claude"}}
	b, _ = json.Marshal(doc)
	if err := os.WriteFile(tp, b, 0o600); err != nil {
		t.Fatal(err)
	}

	r := n.Op(t, "topic", "done", rec.ID)
	if r.Exit != 0 || strings.Contains(r.Stdout, "pending:") {
		t.Fatalf("topic done: exit %d, want 0 and no pending: line: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if ls := n.Op(t, "node", "ls", "--json"); strings.Contains(ls.Stdout, h) {
		t.Fatalf("op node ls still lists host %s: %s", h, ls.Stdout)
	}
	if p := pendingOf(t, n, rec.ID); len(p) != 0 {
		t.Fatalf("topic show pending_reap %v, want none", p)
	}
	if got, err := os.ReadFile(pwPath); err == nil && strings.Contains(string(got), rh) {
		t.Fatalf("peer-workers.json still holds reaped host %s: %s", rh, got)
	}
}
