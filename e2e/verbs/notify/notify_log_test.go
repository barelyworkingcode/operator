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
	n.MustOp(t, "notify", "send", "logged-line")
	if r := n.MustOp(t, "notify", "log"); !strings.Contains(r.Stdout, "logged-line") {
		t.Fatalf("notify log: line missing: %s%s", r.Stdout, r.Stderr)
	}

	t.Run("node_down", func(t *testing.T) {
		f, net := fx.Load(t), fx.LoopNet(t.TempDir())
		ntf, peer := f.StartNode(t, "ntf", net), f.StartNode(t, "peer", net)
		cfg := filepath.Join(ntf.Home, ".op", "notify.json")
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
			ntf.MustOpJSON(t, &out, "notify", "log", "--json")
			return out.Notifications
		}
		peerLog := filepath.Join(peer.Home, ".op", "log", "op.jsonl")
		countOp := func(op string) int {
			b, _ := os.ReadFile(peerLog)
			return strings.Count(string(b), `"op":"`+op+`"`)
		}

		follow(`{"kind":"log"}`)
		// Every probe of the peer opens with a hello, logged before the probe goes on; the peer logs an events
		// call only after its answer, so the cursor call of follow can land after this count.
		helloBefore := countOp("rpc.hello")
		ntf.MustOp(t, "node", "jobs", "run", "notify")
		if dh := countOp("rpc.hello") - helloBefore; dh != 0 {
			t.Fatalf("idle notify scan probed peer: +%d rpc.hello", dh)
		}
		peer.MustOp(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", "boom", "--", "standin crash")
		fx.Eventually(t, 15*time.Second, func() bool {
			return slices.ContainsFunc(entries(), func(e entry) bool {
				return e.Node == peer.Name && e.Session == "boom" && e.State == "dead" && e.Class == "broken" && e.Outcome == "sent"
			})
		})

		peer.MustOp(t, "node", "down")
		fx.Eventually(t, 15*time.Second, func() bool {
			return slices.ContainsFunc(entries(), func(e entry) bool {
				return e.Node == peer.Name && e.State == "down" && e.Class == "broken" && e.Outcome == "sent"
			})
		})

		peer.MustOp(t, "node", "up")
		follow(`{"kind":"log","node_down":false}`)
		peer.MustOp(t, "node", "down")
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
		ntf.MustOp(t, "notify", "send", "after-down")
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
