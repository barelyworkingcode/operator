// Package goal holds the verb tests of internal/cli/goal.
package goal

// verb: goal add
// owns: internal/cli/goal/goal.go, internal/session/goals.go, internal/session/notice_goals.go, internal/session/notice.go, internal/cli/node/node.go

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type goalResp struct {
	Goal  struct{ ID, Text string }
	Goals []struct{ ID, Text string }
}

func logHas(n *fx.Node, opName, id string) bool {
	raw, err := os.ReadFile(filepath.Join(n.Home, ".op", "log", "op.jsonl"))
	return err == nil && strings.Contains(string(raw), `"op":"`+opName+`"`) && strings.Contains(string(raw), id)
}

func TestGoalAddOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "goal", fx.NoJoin())
	if err := os.WriteFile(filepath.Join(n.Home, ".op", "watch.json"), []byte(`{"tick":"1s","goal_remind":"2s"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	n.StartChief(t)
	var added, listed goalResp
	n.MustOpJSON(t, &added, "goal", "add", "Ship release checklist", "--json")
	if info, err := os.Stat(filepath.Join(n.Home, ".op", "goals.json")); added.Goal.ID != "g-1" || added.Goal.Text != "Ship release checklist" || err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("goal add: %+v err=%v info=%v", added.Goal, err, info)
	}
	peekHas := func(a, b string) {
		fx.Eventually(t, 20*time.Second, func() bool {
			p := n.Op(t, "peek", "chief", "-n", "200")
			return p.Exit == 0 && strings.Contains(p.Stdout, a) && strings.Contains(p.Stdout, b)
		})
	}
	peekHas("notice: goals", `"Ship release checklist"`)
	// An owner message cancels a turn a notice started and is answered first; the notice goes again after it.
	fifo := fx.MkFIFO(t, "", "hold")
	n.MustOp(t, "send", "chief", "standin hold-notice "+fifo)
	n.MustOp(t, "wait", "chief", "--timeout", "15s")
	n.WaitState(t, "chief", "busy")
	n.MustOp(t, "send", "chief", "owner first")
	fx.Eventually(t, 20*time.Second, func() bool {
		p := n.Op(t, "peek", "chief", "-n", "200").Stdout
		i := strings.Index(p, "echo: owner first")
		return i >= 0 && i < strings.LastIndex(p, "sent again")
	})
	n.WaitState(t, "chief", "idle")
	if r := n.AsClaim(t, "chief", "ask", "Confirm deploy?"); r.Exit != 0 {
		t.Fatalf("chief ask: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	n.WaitState(t, "chief", "needs-you")
	peekHas("unanswered owner questions:", "q-000001")
	n.MustOp(t, "answer", "chief", "q-000001", "--dismiss")
	n.WaitState(t, "chief", "idle")
	n.MustOp(t, "send", "chief", "standin crash")
	peekHas("tool_died", "auto-resumed")
	n.WaitState(t, "chief", "idle")
	ops := n.Session(t)
	n.WaitState(t, ops, "idle")
	if err := os.WriteFile(filepath.Join(n.Home, ".op", "watch.json"), []byte(`{"tick":"1s","goal_remind":"2s","notices_target":"`+ops+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fx.Eventually(t, 20*time.Second, func() bool {
		p := n.Op(t, "peek", ops, "-n", "200")
		return p.Exit == 0 && strings.Contains(p.Stdout, "notice: goals") && strings.Contains(p.Stdout, `"Ship release checklist"`)
	})
	n.MustOp(t, "slash", "chief", "/clear")
	n.MustOp(t, "stop", "chief")
	n.WaitState(t, "chief", "exited")
	n.MustOp(t, "resume", "chief")
	n.WaitState(t, "chief", "idle")
	n.MustOpJSON(t, &listed, "goal", "ls", "--json")
	if len(listed.Goals) != 1 || listed.Goals[0].ID != "g-1" {
		t.Fatalf("goal ls after clear/stop/resume: %+v", listed.Goals)
	}
	// C1, C2: with no goal left, a killed node's chief is resumed and the new node names the dead pid.
	n.MustOp(t, "goal", "done", "g-1")
	opLog := func() string {
		raw, _ := os.ReadFile(filepath.Join(n.Home, ".op", "log", "op.jsonl"))
		return string(raw)
	}
	before := strings.Count(opLog(), "session.goal_resume")
	raw, err := os.ReadFile(filepath.Join(n.Home, ".op", "node", "node.json"))
	var nj struct{ PID int }
	if err != nil || json.Unmarshal(raw, &nj) != nil || nj.PID == 0 {
		t.Fatalf("node.json: %s err=%v", raw, err)
	}
	proc, _ := os.FindProcess(nj.PID)
	if err := proc.Kill(); err != nil {
		t.Fatal(err)
	}
	// Until the kernel tears the killed node down, its socket still accepts and node up answers "already running".
	fx.Eventually(t, 20*time.Second, func() bool {
		var up struct{ Started bool }
		r := n.Op(t, "node", "up", "--json")
		return r.Exit == 0 && json.Unmarshal([]byte(r.Stdout), &up) == nil && up.Started
	})
	fx.Eventually(t, 20*time.Second, func() bool { return strings.Count(opLog(), "session.goal_resume") > before })
	n.WaitState(t, "chief", "idle")
	warned := false
	for _, l := range strings.Split(opLog(), "\n") {
		warned = warned || strings.Contains(l, `"op":"node.up"`) && strings.Contains(l, `"level":"warn"`) && strings.Contains(l, fmt.Sprintf("pid %d", nj.PID))
	}
	if !warned {
		t.Fatalf("no node.up warn naming pid %d", nj.PID)
	}
}
