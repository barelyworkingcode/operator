package node

// verb: node sync
// owns: internal/cli/node/node_sync.go, internal/fleet/nudge.go

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// TestNodeSyncOK: op node sync <node> and op node sync with no name make an empty peer pull now, with the
// 10-minute timer still pending.
func TestNodeSyncOK(t *testing.T) {
	f := fx.Load(t)
	opc := f.StartNode(t, "opc", fx.NoJoin())
	opn := f.StartNode(t, "opn", fx.NoJoin(), fx.NoTool())
	net := filepath.Join(fx.Root(), "net-"+fx.Name(t, "sn"))
	join := func(n *fx.Node) {
		if r := n.Op(t, "node", "join", "--loop", net, "--name", n.Name); r.Exit != 0 {
			t.Fatalf("join %s: exit %d: %s%s", n.Name, r.Exit, r.Stdout, r.Stderr)
		}
	}
	join(opc)
	syncedAt := func() time.Time {
		r := opn.Op(t, "node", "top", "--json")
		var d struct {
			Chief struct {
				SyncedAt time.Time `json:"synced_at"`
			} `json:"chief"`
		}
		if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &d) != nil {
			return time.Time{}
		}
		return d.Chief.SyncedAt
	}
	if r := opc.Op(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(opc.Home, "chief")); r.Exit != 0 {
		t.Fatalf("chief set: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := opc.Op(t, "start", "chief"); r.Exit != 0 {
		t.Fatalf("start chief: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	// Local templates never stop chief-following; opn joins with leftover templates and still pulls.
	state := filepath.Join(opn.Home, ".op")
	for k, v := range map[string]string{"page-key": "keep-val", "stale-sec": "drop-val"} {
		opn.OpStdin(t, v+"\n", "secret", "add", k)
	}
	secretsBody, _ := os.ReadFile(filepath.Join(state, "secrets.json"))
	os.Remove(filepath.Join(state, "secrets.json"))
	tmplDir := filepath.Join(state, "templates")
	if err := os.MkdirAll(tmplDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"operator-dev.json", "worker.json"} {
		if err := os.WriteFile(filepath.Join(tmplDir, f), []byte(`{"software":[]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// opn joins after the chief is up: only the pull on join can set synced_at, the nudge went out before it was a peer.
	join(opn)
	fx.Eventually(t, 30*time.Second, func() bool { return !syncedAt().IsZero() })
	for _, name := range []string{"operator-dev.json", "worker.json"} {
		if b, err := os.ReadFile(filepath.Join(state, "templates.pre-chiefpin", name)); err != nil || string(b) != `{"software":[]}` {
			t.Fatalf("templates.pre-chiefpin/%s: err=%v body=%q", name, err, b)
		}
	}

	before := syncedAt()
	r := opc.Op(t, "node", "sync", opn.Name)
	if r.Exit != 0 || !strings.Contains(r.Stdout, opn.Name+" sent:") {
		t.Fatalf("op node sync %s: exit %d: %s%s", opn.Name, r.Exit, r.Stdout, r.Stderr)
	}
	fx.Eventually(t, 30*time.Second, func() bool { return syncedAt().After(before) })

	type syncNode struct{ Node, State, Detail string }
	syncJSON := func(args ...string) syncNode {
		t.Helper()
		r := opc.Op(t, append([]string{"node", "sync"}, append(args, "--json")...)...)
		var doc struct{ Nodes []syncNode }
		if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &doc) != nil || len(doc.Nodes) != 1 {
			t.Fatalf("op node sync %v: exit %d: %s%s", args, r.Exit, r.Stdout, r.Stderr)
		}
		return doc.Nodes[0]
	}
	lsPeer := func(name string, env ...string) (opVer, notFollowing, waiting string, hasFacts bool) {
		t.Helper()
		r := opc.OpEnv(t, env, "node", "ls", "--json")
		var d struct {
			Hosts []struct {
				Name              string `json:"name"`
				OpVersion         string `json:"op_version"`
				NotFollowingChief string `json:"not_following_chief"`
				WaitingForChief   string `json:"waiting_for_chief"`
				Facts             *struct {
					OpVersion string `json:"op_version"`
				} `json:"facts"`
			}
		}
		if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &d) != nil {
			return "", "", "", false
		}
		for _, h := range d.Hosts {
			if h.Name == name {
				return h.OpVersion, h.NotFollowingChief, h.WaitingForChief, h.Facts != nil && h.Facts.OpVersion != ""
			}
		}
		return "", "", "", false
	}

	before = syncedAt()
	if got := syncJSON(); got.Node != opn.Name || got.State != "sent" || got.Detail == "" {
		t.Fatalf("op node sync --json: %+v", got)
	}
	fx.Eventually(t, 30*time.Second, func() bool { return syncedAt().After(before) })
	if r := opn.Op(t, "node", "jobs", "run", "sync"); r.Exit != 0 {
		t.Fatalf("node jobs run sync: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}

	// Planting leftover local config on a synced peer backs it up once, drops/strips it, and keeps facts clean.
	planted := map[string]string{
		"projects.json": `{"projects":[{"name":"local-p","dir":"/tmp"}]}`,
		"software.json": `{"recipes":{"demo":{"kind":"apt","packages":["jq"]}}}`,
		"hosts.json":    `{"hosts":[{"name":"local","kind":"local","tools":[{"name":"stale","adapter":"claude","path":"/bin/true"}]},{"name":"keep-c","kind":"container","container":{"template":"worker"}}]}`,
		"secrets.json":  string(secretsBody),
	}
	for name, body := range planted {
		os.WriteFile(filepath.Join(state, name), []byte(body), 0o600)
	}
	got := syncJSON(opn.Name)
	if got.Node != opn.Name || got.State != "sent" || !strings.Contains(got.Detail, "migrated:") {
		t.Fatalf("sync with leftover local config: %+v", got)
	}
	for name, body := range planted {
		if b, err := os.ReadFile(filepath.Join(state, name+".pre-chiefpin")); err != nil || string(b) != body || !strings.Contains(got.Detail, name) {
			t.Fatalf("migrated %s: detail=%q err=%v body=%q", name, got.Detail, err, b)
		}
	}
	for _, gone := range []string{"projects.json", "software.json", "templates/operator-dev.json", "templates/worker.json"} {
		if _, err := os.Stat(filepath.Join(state, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s still present after migration: %v", gone, err)
		}
	}
	for file, want := range map[string][2]string{"hosts.json": {"keep-c", "stale"}, "secrets.json": {"page-key", "stale-sec"}} {
		if b, err := os.ReadFile(filepath.Join(state, file)); err != nil || !strings.Contains(string(b), want[0]) || strings.Contains(string(b), want[1]) {
			t.Fatalf("migrated %s: err=%v body=%q", file, err, b)
		}
	}
	os.MkdirAll(tmplDir, 0o700)
	cf := filepath.Join(tmplDir, "worker.Containerfile")
	os.WriteFile(cf, []byte("FROM debian:bookworm\n"), 0o600)
	if again := syncJSON(opn.Name); again.State != "sent" || strings.Contains(again.Detail, "migrated:") {
		t.Fatalf("second sync should not migrate again: %+v", again)
	}
	if _, err := os.Stat(cf); err != nil {
		t.Fatalf("templates/worker.Containerfile was moved on sync: %v", err)
	}
	if extras, _ := filepath.Glob(filepath.Join(state, "*.pre-chiefpin.*")); len(extras) > 0 {
		t.Fatalf("second sync created extra backups: %v", extras)
	}
	if ver, nf, wait, ok := lsPeer(opn.Name); ver == "" || !ok || nf != "" || wait != "" {
		t.Fatalf("op node ls after migration: op_version=%q facts=%v not_following_chief=%q waiting_for_chief=%q", ver, ok, nf, wait)
	}
	// A pulled peer is not following once its last pull is older than the limit; the limit is set for this one call.
	if _, nf, _, _ := lsPeer(opn.Name, "OP_FOLLOW_WITHIN=1ns"); nf == "" {
		t.Fatal("op node ls with OP_FOLLOW_WITHIN=1ns: not_following_chief empty for a peer whose last pull is older")
	}

	before = syncedAt()
	if r := opc.Lifecycle(t, "node", "restart"); r.Exit != 0 {
		t.Fatalf("chief node restart: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var lastVer, lastNF string
	var lastFacts, lastSynced bool
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("after chief restart: op_version=%q facts=%v not_following_chief=%q synced_after=%v", lastVer, lastFacts, lastNF, lastSynced)
		}
	})
	// Once opc's hello carries the chief role (seen by opn), a follower without facts is waiting, not flagged.
	chiefRole := func() bool {
		r := opn.Op(t, "node", "ls", "--json")
		var d struct {
			Hosts []struct {
				Name string
				Mesh struct{ Roles []string }
			}
		}
		if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &d) != nil {
			return false
		}
		for _, h := range d.Hosts {
			if h.Name == opc.Name {
				return slices.Contains(h.Mesh.Roles, "chief")
			}
		}
		return false
	}
	fx.Eventually(t, 30*time.Second, func() bool {
		gated := chiefRole()
		var wait string
		lastVer, lastNF, wait, lastFacts = lsPeer(opn.Name)
		if lastVer != "" && !lastFacts && (lastNF != "" || gated && wait == "") {
			t.Fatalf("follower without facts after chief restart: chief_role=%v waiting_for_chief=%q not_following_chief=%q", gated, wait, lastNF)
		}
		lastSynced = syncedAt().After(before)
		return lastFacts && lastNF == "" && lastSynced
	})
}
