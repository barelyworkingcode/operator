// Package nodeupgrade holds the verb tests of internal/cli/nodeupgrade.
package nodeupgrade

// verb: node restart
// owns: internal/cli/nodeupgrade/node_restart.go, internal/node/restart.go, internal/session/notice.go, internal/session/resume_handover.go

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func pidOf(t *testing.T, n *fx.Node) int {
	t.Helper()
	var d struct{ PID int }
	r := n.MustOpJSON(t, &d, "node", "up", "--json")
	if d.PID == 0 {
		t.Fatalf("no pid in %s", r.Stdout)
	}
	return d.PID
}

func TestNodeRestartOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	n.StartChief(t)
	n.MustOp(t, "goal", "add", "Keep release moving")
	var ver struct{ Version string }
	n.MustOpJSON(t, &ver, "version", "--json")
	before := pidOf(t, n)
	if r := n.OpNoLogin(t, "node", "restart", "--live"); r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if after := pidOf(t, n); after == before {
		t.Fatalf("pid %d did not change", before)
	}
	n.WaitState(t, "chief", "idle")
	var peek string
	fx.Eventually(t, 20*time.Second, func() bool {
		p := n.Op(t, "peek", "chief", "-n", "200")
		peek = p.Stdout
		return p.Exit == 0 && strings.Contains(peek, "notice: restarted") &&
			strings.Contains(peek, ver.Version) && strings.Contains(peek, `"Keep release moving"`)
	})
	if got := strings.Count(peek, "notice: restarted"); got != 1 {
		t.Fatalf("notice: restarted count = %d, want 1:\n%s", got, peek)
	}
}

// evidence: topic leads stayed exited (upgrade) after a node swap. A restart ends and
// resumes sessions by the same handover.
func TestNodeRestartResumesLead(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op4")
	n.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(n.Home, "chief"))
	var leads []string
	for i := 0; i < 3; i++ {
		var topic struct {
			Lead string `json:"lead"`
		}
		n.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "resumelead"+string(rune('a'+i))), "--json")
		leads = append(leads, topic.Lead)
	}
	worker := n.Session(t)
	sort.Strings(leads)
	for _, l := range leads {
		n.WaitState(t, l, "idle")
	}
	n.MustOp(t, "node", "restart")
	var at []time.Time
	for _, l := range leads {
		n.WaitState(t, l, "idle")
		var doc struct {
			Lines []struct {
				Time time.Time `json:"time"`
			} `json:"lines"`
		}
		lg := n.MustOpJSON(t, &doc, "logs", l, "--event", "session.resume", "--json")
		if len(doc.Lines) == 0 {
			t.Fatalf("no session.resume line for %s: %s", l, lg.Stdout)
		}
		at = append(at, doc.Lines[len(doc.Lines)-1].Time)
	}
	sort.Slice(at, func(i, j int) bool { return at[i].Before(at[j]) })
	for i := 1; i < len(at); i++ {
		if gap := at[i].Sub(at[i-1]); gap < 3*time.Second {
			t.Fatalf("resumes %d and %d are %s apart, want >= 3s: %v", i-1, i, gap, at)
		}
	}
	if row, ok := n.Ps(t, worker); !ok || row.State != "exited" {
		t.Fatalf("worker %s after the restart: %+v, want exited and not resumed", worker, row)
	}
}
