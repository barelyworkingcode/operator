package notify

// verb: notify log
// owns: internal/cli/notify/, internal/notify/, internal/mesh/notify.go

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

func TestNotifyLogOK(t *testing.T) {
	t.Parallel()
	n := notifyNode(t)
	if r := n.Op(t, "notify", "send", "logged-line"); r.Exit != 0 {
		t.Fatalf("notify send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r := n.Op(t, "notify", "log")
	if r.Exit != 0 || !strings.Contains(r.Stdout, "logged-line") {
		t.Fatalf("notify log: exit %d, line missing: %s%s", r.Exit, r.Stdout, r.Stderr)
	}

	t.Run("node_down", func(t *testing.T) {
		f, net := fx.Load(t), fx.LoopNet(t.TempDir())
		ntf, peer := f.StartNode(t, "ntf", net), f.StartNode(t, "peer", net)
		cfg := filepath.Join(ntf.Home, ".op", "notify.json")
		must := func(n *fx.Node, args ...string) fx.Result {
			r := n.Op(t, args...)
			if r.Exit != 0 {
				t.Fatalf("op %v: exit %d: %s%s", args, r.Exit, r.Stdout, r.Stderr)
			}
			return r
		}
		follow := func(body string) {
			if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			fx.Eventually(t, 15*time.Second, func() bool {
				var out struct{ Notify struct{ Nodes []string } }
				r := ntf.Op(t, "node", "up", "--notify", "--json")
				return r.Exit == 0 && json.Unmarshal([]byte(r.Stdout), &out) == nil && slices.Contains(out.Notify.Nodes, peer.Name)
			})
		}
		type entry struct{ Node, Session, State, Class, Outcome, Text string }
		entries := func() []entry {
			var out struct{ Notifications []entry }
			if err := json.Unmarshal([]byte(must(ntf, "notify", "log", "--json").Stdout), &out); err != nil {
				t.Fatal(err)
			}
			return out.Notifications
		}
		peerLog := filepath.Join(peer.Home, ".op", "log", "op.jsonl")
		countOp := func(op string) int {
			b, _ := os.ReadFile(peerLog)
			return strings.Count(string(b), `"op":"`+op+`"`)
		}

		follow(`{"kind":"log"}`)
		helloBefore, eventsBefore := countOp("rpc.hello"), countOp("rpc.events")
		must(ntf, "node", "jobs", "run", "notify")
		if dh, de := countOp("rpc.hello")-helloBefore, countOp("rpc.events")-eventsBefore; dh != 0 || de != 0 {
			t.Fatalf("idle notify scan probed peer: +%d rpc.hello, +%d rpc.events", dh, de)
		}
		must(peer, "start", "local", "claude", "--dir", t.TempDir(), "--name", "boom", "--", "standin crash")
		fx.Eventually(t, 15*time.Second, func() bool {
			return slices.ContainsFunc(entries(), func(e entry) bool {
				return e.Node == peer.Name && e.Session == "boom" && e.State == "dead" && e.Class == "broken" && e.Outcome == "sent"
			})
		})

		must(peer, "node", "down")
		fx.Eventually(t, 15*time.Second, func() bool {
			return slices.ContainsFunc(entries(), func(e entry) bool {
				return e.Node == peer.Name && e.State == "down" && e.Class == "broken" && e.Outcome == "sent"
			})
		})

		must(peer, "node", "up")
		follow(`{"kind":"log","node_down":false}`)
		must(peer, "node", "down")
		fx.Eventually(t, 15*time.Second, func() bool {
			b, _ := os.ReadFile(filepath.Join(ntf.Home, ".op", "log", "op.jsonl"))
			n := 0
			for _, l := range strings.Split(string(b), "\n") {
				if strings.Contains(l, `"notify.follow"`) && strings.Contains(l, peer.Name) {
					n++
				}
			}
			return n >= 2
		})
		must(ntf, "notify", "send", "after-down")
		downs, afterSent := 0, false
		for _, e := range entries() {
			if e.State == "down" {
				downs++
			}
			afterSent = afterSent || (strings.Contains(e.Text, "after-down") && e.Outcome == "sent")
		}
		if downs != 1 || !afterSent {
			t.Fatalf("want 1 down entry and after-down sent, got downs=%d afterSent=%v", downs, afterSent)
		}
	})
}
