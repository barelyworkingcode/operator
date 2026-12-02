package node

// verb: node jobs run
// owns: internal/cli/node/node_jobs.go, internal/schedule/, internal/cli/node/node_sweep.go, internal/session/notice.go, internal/mesh/peer_sessions.go

import (
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

//go:embed testdata/TestNodeJobsRunOK.golden
var testNodeJobsRunOKGolden string

// TestNodeJobsRunOK: op node jobs run sweep waits for the run and removes this node's exited container.
func TestNodeJobsRunOK(t *testing.T) {
	f := fx.Load(t)
	n := f.StartNode(t, "op4", fx.NoJoin(), fx.Env("OP_SWEEP_OLDER_THAN", "0s"))
	state := filepath.Join(n.Home, ".op")
	fx.Eventually(t, 15*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(state, "sweep.json"))
		return err == nil
	})
	id, err := os.ReadFile(filepath.Join(state, "authz", "node.id"))
	if err != nil {
		t.Fatal(err)
	}
	name := fx.Name(t, "optest-"+f.Run+"-jr")
	t.Cleanup(func() { exec.Command("docker", "rm", "-f", name).Run() })
	sweepDocker(t, "", "run", "--name", name, "--label", sweepNodeLabel+"="+strings.TrimSpace(string(id)),
		"--label", "com.barelyworkingcode.op.project="+name, "debian:trixie-slim", "true")

	r := n.Op(t, "node", "jobs", "run", "sweep", "--json")
	if r.Exit != 0 {
		t.Fatalf("node jobs run sweep: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var s jobStatus
	r.JSON(t, &s)
	if s.LastResult != "ok" {
		t.Fatalf("status %+v, want last_result ok", s)
	}
	if dockerHas("container", name) {
		t.Fatal("the exited container is still there after jobs run sweep")
	}
	fx.Golden(t, testNodeJobsRunOKGolden, fx.EngineCalls(t, name), map[string]string{name: "<name>"})

	t.Run("watch", func(t *testing.T) {
		net := fx.LoopNet(t.TempDir())
		chief := f.StartNode(t, "jrc", net)
		chief.StartChief(t)
		peer := f.StartNode(t, "jrp", net)
		must := func(r fx.Result) fx.Result {
			t.Helper()
			if r.Exit != 0 {
				t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
			return r
		}
		fx.Eventually(t, 30*time.Second, func() bool {
			r := chief.Op(t, "node", "ls", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"`+peer.Name+`"`)
		})
		must(chief.Op(t, "node", "add", peer.Name))
		must(chief.Op(t, "node", "set", peer.Name, "--isolation", "host", "--offers", "container=docker"))
		must(peer.Op(t, "node", "jobs", "run", "sync"))
		var topic struct{ ID, Lead string }
		must(chief.Op(t, "topic", "new", fx.Name(t, "jrt"), "--json")).JSON(t, &topic)
		name := fx.Name(t, "jrw")
		w := peer.Name + "/" + name
		must(chief.AsWorker(t, topic.Lead, "start", peer.Name, "claude", "--topic", topic.ID, "--dir", t.TempDir(), "--name", name, "--idle", "2s"))
		must(chief.AsWorker(t, topic.Lead, "send", w, "hello"))
		must(chief.AsWorker(t, topic.Lead, "wait", w, "--timeout", "30s"))
		count := func(op string) int {
			b, _ := os.ReadFile(filepath.Join(peer.Home, ".op", "log", "op.jsonl"))
			return strings.Count(string(b), `"op":"`+op+`"`)
		}
		h0, p0 := count("rpc.hello"), count("rpc.ps")
		watch := filepath.Join(chief.Home, ".op", "watch.json")
		if err := os.WriteFile(watch, []byte(`{"tick":"1s","idle_notice":"1h"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		fx.Eventually(t, 30*time.Second, func() bool {
			return strings.Contains(chief.Op(t, "peek", topic.Lead, "-n", "80").Stdout, w+" idle for")
		})
		if err := os.WriteFile(watch, []byte(`{"tick":"1h"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		must(chief.Op(t, "node", "jobs", "run", "watch"))
		if dh, dp := count("rpc.hello")-h0, count("rpc.ps")-p0; dp < 1 || dh != dp {
			t.Fatalf("watch dialled the peer: +%d rpc.hello for +%d rpc.ps, want one hello per ps", dh, dp)
		}
	})
}
