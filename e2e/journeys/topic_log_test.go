package journeys

// journey: a topic with its log
// owns: internal/session/topic_log.go, internal/session/topic_lead.go, internal/session/topic_members.go, internal/session/topic_audit.go, internal/session/topic_lifecycle.go, internal/session/pair.go, internal/session/notice.go, internal/session/topic_stamp.go, internal/cli/topic/, internal/cli/pair/, internal/topic/

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	type logLine struct {
		ID          string    `json:"id"`
		Time        time.Time `json:"time"`
		FromSession string    `json:"from_session"`
		ToSession   string    `json:"to_session"`
		Text        string    `json:"text"`
		Entries     *struct {
			First int `json:"first"`
			Last  int `json:"last"`
		} `json:"entries"`
	}
	readLog := func(t *testing.T) []logLine {
		t.Helper()
		r := op1.MustOp(t, "topic", "log", topic.ID, "--json")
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
		r := op1.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "jtlog"), "--json")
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
			op1.MustAsWorker(t, topic.Lead, args...)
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
			op1.MustAsWorker(t, topic.Lead, "send", target(w), msg)
			op1.MustAsWorker(t, topic.Lead, "wait", target(w), "--timeout", "60s")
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
			if !slices.ContainsFunc(lines, func(l logLine) bool {
				return strings.HasSuffix(l.FromSession, "/"+topic.Lead) && strings.HasSuffix(l.ToSession, "/"+w.name)
			}) {
				t.Errorf("%s: the PM's message to it is not in the log", w.name)
			}
			if l.Time.IsZero() {
				t.Errorf("%s: reply line has no time", w.name)
			} else if _, off := l.Time.Zone(); off != 0 {
				t.Errorf("%s: reply time %s is not UTC", w.name, l.Time)
			}
			if len(l.Text) == 0 || len(l.Text) > 128<<10 {
				t.Errorf("%s: reply text is %d bytes, want 1..131072", w.name, len(l.Text))
			}
		}
		// A worker's reply names the transcript entries behind it, on the node that holds the worker.
		for _, w := range workers {
			e := replyOf(lines, w).Entries
			if e == nil || e.First < 1 || e.Last < e.First {
				t.Errorf("%s: reply entries %+v, want 1 <= first <= last", w.name, e)
				continue
			}
			var tr struct {
				Entries []struct {
					N int `json:"n"`
				} `json:"entries"`
			}
			w.node.PipeRPC(t, "transcript", map[string]any{"name": w.name, "before": e.Last + 1, "limit": e.Last - e.First + 1}, &tr)
			if len(tr.Entries) != e.Last-e.First+1 || tr.Entries[0].N != e.First || tr.Entries[len(tr.Entries)-1].N != e.Last {
				t.Errorf("%s: transcript for entries %+v returned %+v", w.name, e, tr.Entries)
			}
		}
		var doc struct {
			Refusals []struct {
				Caller string `json:"caller"`
				Method string `json:"method"`
			} `json:"refusals"`
		}
		op1.MustOpJSON(t, &doc, "node", "refusals", "--json")
		for _, e := range doc.Refusals {
			if strings.Contains(e.Caller, topic.Lead) && (e.Method == "config.get" || e.Method == "topic.record") {
				t.Errorf("the lead's CLI made a call its role refuses: %s by %s", e.Method, e.Caller)
			}
		}
	})
	t.Run("3 pair two workers; audit and members list them", func(t *testing.T) {
		op1.MustOp(t, "pair", "add", workers[0].name, workers[1].name)
		paired = true
		op1.MustOp(t, "pair", "ls", "--json")
		a := op1.MustOp(t, "topic", "audit", topic.ID, "--json")
		if !strings.Contains(a.Stdout, workers[0].name) {
			t.Errorf("topic audit does not name %s: %s", workers[0].name, a.Stdout)
		}
		m := op1.MustAsWorker(t, workers[0].name, "topic", "members", "--json")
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
		op1.MustOp(t, "topic", "done", topic.ID)
		op1.MustOp(t, "topic", "reopen", topic.ID)
		op1.MustOpJSON(t, &topic, "topic", "show", topic.ID, "--json")
		if topic.Status != "open" {
			t.Fatalf("status %q, want open", topic.Status)
		}
	})
	t.Run("6 a PM-only topic idles and a PM send advances last_message_at", func(t *testing.T) {
		if err := os.WriteFile(watch, []byte(`{"tick":"1s","idle_notice":"2s"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		var pmTopic struct {
			ID            string    `json:"id"`
			Lead          string    `json:"lead"`
			LastMessageAt time.Time `json:"last_message_at"`
		}
		op1.MustOpJSON(t, &pmTopic, "topic", "new", fx.Name(t, "jtpm"), "--json")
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
		op1.MustOpJSON(t, &pmTopic, "topic", "show", pmTopic.ID, "--json")
		before := pmTopic.LastMessageAt
		if r := op1.AsClaim(t, pmTopic.Lead, "send", "chief", "waiting on review"); r.Exit != 0 {
			t.Fatalf("pm send chief: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		op1.MustOpJSON(t, &pmTopic, "topic", "show", pmTopic.ID, "--json")
		if !pmTopic.LastMessageAt.After(before) {
			t.Fatalf("last_message_at did not advance after PM send: before=%s after=%s", before, pmTopic.LastMessageAt)
		}
	})
}
