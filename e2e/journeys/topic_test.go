package journeys

// journey: a topic with workers: hello, respond, archive
// owns: internal/cli/topic/, internal/topic/, internal/session/topic_handlers.go, internal/session/topic_lead.go, internal/session/topic_lifecycle.go, internal/session/topic_members.go, internal/session/topic_audit.go, internal/cli/start/, internal/cli/send/, internal/cli/wait/, internal/session/wait.go

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestJourneyTopic(t *testing.T) {
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	var topic struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Lead   string `json:"lead"`
	}
	type worker struct {
		node *fx.Node
		name string
	}
	var workers []worker
	// target is how the PM, on op1, names a worker.
	target := func(w worker) string {
		if w.node == op1 {
			return w.name
		}
		return w.node.Name + "/" + w.name
	}
	t.Cleanup(func() {
		for _, w := range workers {
			w.node.Op(t, "kill", w.name)
		}
		if topic.ID != "" {
			op1.Op(t, "topic", "done", topic.ID)
		}
	})
	t.Run("1 topic new", func(t *testing.T) {
		r := op1.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "jtopic"), "--json")
		if topic.ID == "" || topic.Lead == "" {
			t.Fatalf("no id or lead: %s", r.Stdout)
		}
	})
	t.Run("2 the PM starts three workers", func(t *testing.T) {
		for _, node := range []*fx.Node{op1, op1, op2} {
			w := worker{node, fx.Name(t, "jw")}
			dest := "local"
			if node == op2 {
				dest = op2.Name
			}
			dir := t.TempDir()
			op1.MustAsWorker(t, topic.Lead, "start", dest, "claude", "--topic", topic.ID, "--dir", dir, "--name", w.name)
			workers = append(workers, w)
		}
	})
	t.Run("3 the PM says hello to each", func(t *testing.T) {
		for _, w := range workers {
			op1.MustAsWorker(t, topic.Lead, "send", target(w), "hello")
		}
	})
	t.Run("4 the PM waits for each", func(t *testing.T) {
		for _, w := range workers {
			op1.MustAsWorker(t, topic.Lead, "wait", target(w), "--timeout", "60s")
		}
	})
	t.Run("5 members and audit list the workers", func(t *testing.T) {
		// A PM holds no topic binding (it has LeadOf, not Topic), so members runs as a bound worker.
		r := op1.MustAsWorker(t, workers[0].name, "topic", "members", "--json")
		var doc struct {
			Members []struct {
				Target string `json:"target"`
			} `json:"members"`
		}
		r.JSON(t, &doc)
		a := op1.MustOp(t, "topic", "audit", topic.ID, "--json")
		// Members and audit are this node's: the op2 worker is checked bound in step 6 instead.
		for _, w := range workers[:2] {
			found := false
			for _, m := range doc.Members {
				found = found || strings.HasSuffix(m.Target, "/"+w.name)
			}
			if !found {
				t.Errorf("%s is not in topic members: %s", w.name, r.Stdout)
			}
			started := false
			for _, line := range strings.Split(strings.TrimSpace(a.Stdout), "\n") {
				var row struct{ Action, Target string }
				if json.Unmarshal([]byte(line), &row) == nil && row.Action == "start" && strings.HasSuffix(row.Target, "/"+w.name) {
					started = true
				}
			}
			if !started {
				t.Errorf("no start row for %s in topic audit: %s", w.name, a.Stdout)
			}
		}
	})
	t.Run("5b a remote worker's chief send and ask reach its PM", func(t *testing.T) {
		// The worker on op2 is bound to a topic whose store is on op1. Its `chief` is that topic's PM, not a chief on op2.
		w := workers[2]
		sent, asked, forwarded := fx.Name(t, "jmsg"), fx.Name(t, "jask"), fx.Name(t, "jfwd")
		op2.MustAsWorker(t, w.name, "send", "chief", sent)
		op2.MustAsWorker(t, w.name, "ask", asked, "--to", "chief")
		op2.MustAsWorker(t, w.name, "ask", forwarded)
		fx.Eventually(t, 15*time.Second, func() bool {
			p := op1.Op(t, "peek", topic.Lead, "-n", "200")
			return strings.Contains(p.Stdout, sent) && strings.Contains(p.Stdout, asked) && strings.Contains(p.Stdout, forwarded)
		})
		if p := op1.Op(t, "peek", "chief", "-n", "200"); strings.Contains(p.Stdout, sent) || strings.Contains(p.Stdout, asked) || strings.Contains(p.Stdout, forwarded) {
			t.Errorf("the root chief received the topic worker's text: %s", p.Stdout)
		}
	})
	t.Run("6 topic done unbinds the workers", func(t *testing.T) {
		if row, _ := op2.Ps(t, workers[2].name); row.Name == "" {
			t.Fatalf("%s is not on op2", workers[2].name)
		}
		op1.MustOp(t, "topic", "done", topic.ID)
		op1.MustOpJSON(t, &topic, "topic", "show", topic.ID, "--json")
		if topic.Status != "done" {
			t.Fatalf("status %q, want done", topic.Status)
		}
		for _, node := range []*fx.Node{op1, op2} {
			for _, s := range node.PsRows(t, "local") {
				for _, w := range workers {
					if w.node == node && s.Name == w.name && s.Topic != "" {
						t.Errorf("%s is still bound to %s", w.name, s.Topic)
					}
				}
			}
		}
	})
}
