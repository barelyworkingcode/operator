package journeys

// journey: a topic with its log
// owns: internal/session/topic_log.go, internal/session/topic_lead.go, internal/session/topic_members.go, internal/session/topic_audit.go, internal/session/topic_lifecycle.go, internal/session/pair.go, internal/session/notice.go, internal/session/topic_stamp.go, internal/cli/topic/, internal/cli/pair/, internal/topic/

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestJourneyTopicLog(t *testing.T) {
	// Serial: it writes op1's watch.json, one file per node.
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
	target := func(w worker) string {
		if w.node == op1 {
			return w.name
		}
		return w.node.Name + "/" + w.name
	}
	watch := filepath.Join(op1.Home, ".op", "watch.json")
	paired := false
	t.Cleanup(func() {
		os.Remove(watch)
		if paired {
			op1.Op(t, "pair", "rm", workers[0].name, workers[1].name)
		}
		for _, w := range workers {
			w.node.Op(t, "kill", w.name)
		}
		if topic.ID != "" {
			op1.Op(t, "topic", "done", topic.ID)
		}
	})
	ok := func(t *testing.T, what string, r fx.Result) {
		t.Helper()
		if r.Exit != 0 {
			t.Fatalf("%s: exit %d: %s%s", what, r.Exit, r.Stdout, r.Stderr)
		}
	}
	type logLine struct {
		ID          string    `json:"id"`
		Time        time.Time `json:"time"`
		FromSession string    `json:"from_session"`
		Text        string    `json:"text"`
	}
	readLog := func(t *testing.T) []logLine {
		t.Helper()
		r := op1.Op(t, "topic", "log", topic.ID, "--json")
		ok(t, "topic log", r)
		var out []logLine
		for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
			var l logLine
			if json.Unmarshal([]byte(line), &l) == nil {
				out = append(out, l)
			}
		}
		return out
	}
	reply := regexp.MustCompile(`^reply/[0-9a-f]{32}/[1-9][0-9]*$`)
	replyOf := func(lines []logLine, w worker) *logLine {
		for i, l := range lines {
			if strings.HasSuffix(l.FromSession, "/"+w.name) && reply.MatchString(l.ID) {
				return &lines[i]
			}
		}
		return nil
	}

	t.Run("1 a topic with a PM and three workers", func(t *testing.T) {
		r := op1.Op(t, "topic", "new", fx.Name(t, "jtlog"), "--json")
		ok(t, "topic new", r)
		r.JSON(t, &topic)
		if topic.ID == "" || topic.Lead == "" {
			t.Fatalf("no id or lead: %s", r.Stdout)
		}
		for i, node := range []*fx.Node{op1, op1, op2} {
			w := worker{node, fx.Name(t, "jtw")}
			dest := "local"
			if node == op2 {
				dest = op2.Name
			}
			args := []string{"start", dest, "claude", "--topic", topic.ID, "--dir", t.TempDir(), "--name", w.name}
			if i == 2 {
				args = append(args, "--idle", "2s")
			}
			ok(t, "start "+dest, op1.AsWorker(t, topic.Lead, args...))
			workers = append(workers, w)
		}
	})
	t.Run("2 each worker's reply is recorded in the log", func(t *testing.T) {
		// The first worker's reply is longer than the cap, so the record cuts it.
		for i, w := range workers {
			msg := "hello"
			if i == 0 {
				msg = "standin sh head -c 140000 /dev/zero | tr '\\0' x"
			}
			ok(t, "send "+w.name, op1.AsWorker(t, topic.Lead, "send", target(w), msg))
			ok(t, "wait "+w.name, op1.AsWorker(t, topic.Lead, "wait", target(w), "--timeout", "60s"))
		}
		var lines []logLine
		fx.Eventually(t, 30*time.Second, func() bool {
			lines = readLog(t)
			for _, w := range workers {
				if replyOf(lines, w) == nil {
					return false
				}
			}
			return true
		})
		for _, w := range workers {
			l := replyOf(lines, w)
			if l.Time.IsZero() {
				t.Errorf("%s: reply line has no time", w.name)
			} else if _, off := l.Time.Zone(); off != 0 {
				t.Errorf("%s: reply time %s is not UTC", w.name, l.Time)
			}
			if len(l.Text) == 0 || len(l.Text) > 128<<10 {
				t.Errorf("%s: reply text is %d bytes, want 1..131072", w.name, len(l.Text))
			}
		}
		r := op1.Op(t, "node", "refusals", "--json")
		ok(t, "refusals", r)
		var doc struct {
			Refusals []struct {
				Caller string `json:"caller"`
				Method string `json:"method"`
			} `json:"refusals"`
		}
		r.JSON(t, &doc)
		for _, e := range doc.Refusals {
			if strings.Contains(e.Caller, topic.Lead) && (e.Method == "config.get" || e.Method == "topic.record") {
				t.Errorf("the lead's CLI made a call its role refuses: %s by %s", e.Method, e.Caller)
			}
		}
	})
	t.Run("3 pair two workers; audit and members list them", func(t *testing.T) {
		ok(t, "pair", op1.Op(t, "pair", "add", workers[0].name, workers[1].name))
		paired = true
		ok(t, "pairs", op1.Op(t, "pair", "ls", "--json"))
		a := op1.Op(t, "topic", "audit", topic.ID, "--json")
		ok(t, "topic audit", a)
		if !strings.Contains(a.Stdout, workers[0].name) {
			t.Errorf("topic audit does not name %s: %s", workers[0].name, a.Stdout)
		}
		m := op1.AsWorker(t, workers[0].name, "topic", "members", "--json")
		ok(t, "topic members", m)
		if !strings.Contains(m.Stdout, workers[1].name) {
			t.Errorf("topic members does not list %s: %s", workers[1].name, m.Stdout)
		}
	})
	t.Run("4 the PM hears of an idle worker", func(t *testing.T) {
		// Before done, which stops the workers. A topic worker's notices go to its PM. Only the PM's node reads the peer's ps rows, so op2's worker is idle on another node's clock.
		if err := os.WriteFile(watch, []byte(`{"tick":"1s","idle_notice":"1h","stall_notice":"1s","cache_notice_default":"50m","keepwarm":true,"keepwarm_min_interval":"5m"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		w := workers[2]
		if row, _ := op2.Ps(t, w.name); row.Name == "" {
			t.Fatalf("%s is not on op2", w.name)
		}
		fx.Eventually(t, 25*time.Second, func() bool {
			p := op1.Op(t, "peek", topic.Lead, "-n", "80")
			return strings.Contains(p.Stdout, "/"+w.name+" idle for")
		})
	})
	t.Run("5 done, then reopen", func(t *testing.T) {
		ok(t, "topic done", op1.Op(t, "topic", "done", topic.ID))
		ok(t, "topic reopen", op1.Op(t, "topic", "reopen", topic.ID))
		s := op1.Op(t, "topic", "show", topic.ID, "--json")
		ok(t, "topic show", s)
		s.JSON(t, &topic)
		if topic.Status != "open" {
			t.Fatalf("status %q, want open", topic.Status)
		}
	})
	t.Run("6 a PM-only topic idles and a PM send advances last_message_at", func(t *testing.T) {
		if err := os.WriteFile(watch, []byte(`{"tick":"1s","idle_notice":"2s"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		r := op1.Op(t, "topic", "new", fx.Name(t, "jtpm"), "--json")
		ok(t, "topic new pm-only", r)
		var pmTopic struct {
			ID            string    `json:"id"`
			Lead          string    `json:"lead"`
			LastMessageAt time.Time `json:"last_message_at"`
		}
		r.JSON(t, &pmTopic)
		t.Cleanup(func() { op1.Op(t, "topic", "done", pmTopic.ID) })

		chiefNotice := func(kind, want1, want2 string) bool {
			p := op1.Op(t, "peek", "chief", "-n", "300")
			for _, block := range strings.Split(p.Stdout, "notice: ")[1:] {
				if strings.HasPrefix(block, kind) && strings.Contains(block, want1) && (want2 == "" || strings.Contains(block, want2)) {
					return true
				}
			}
			return false
		}

		// 1. The PM's idle notice routes to root chief.
		fx.Eventually(t, 15*time.Second, func() bool {
			return chiefNotice("idle", "local/"+pmTopic.Lead+" idle for", "")
		})

		// 2. A PM send advances last_message_at.
		s1 := op1.Op(t, "topic", "show", pmTopic.ID, "--json")
		ok(t, "topic show before send", s1)
		s1.JSON(t, &pmTopic)
		before := pmTopic.LastMessageAt
		ok(t, "pm send chief", op1.AsClaim(t, pmTopic.Lead, "send", "chief", "waiting on review"))
		s2 := op1.Op(t, "topic", "show", pmTopic.ID, "--json")
		ok(t, "topic show after send", s2)
		s2.JSON(t, &pmTopic)
		if !pmTopic.LastMessageAt.After(before) {
			t.Fatalf("last_message_at did not advance after PM send: before=%s after=%s", before, pmTopic.LastMessageAt)
		}
	})
}
