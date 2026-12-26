package topic

// verb: topic new
// owns: internal/session/topic_chief.go, internal/session/topic_lead.go, internal/session/cold.go

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type logRow struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	FromSession string `json:"from_session"`
	Text        string `json:"text"`
	Time        string `json:"time"`
}

func logRows(t *testing.T, n *fx.Node, id string) []logRow {
	t.Helper()
	r := n.Op(t, "topic", "log", id, "--json")
	var rows []logRow
	for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
		var row logRow
		if json.Unmarshal([]byte(line), &row) == nil {
			rows = append(rows, row)
		}
	}
	return rows
}

// TestTopicPostOK: a post is a topic with no lead; the owner's first send starts the lead on the post text and bumps the topic;
// a lead idle past its cache window hibernates and the owner's next send wakes it on its conversation.
//
// evidence: the owner asked for scheduled posts that wake a chief only when the owner replies.
func TestTopicPostOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "post", fx.NoJoin())
	n.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(n.Home, "chief"))

	postText := fx.Name(t, "post-text")
	file := filepath.Join(t.TempDir(), "post.md")
	if err := os.WriteFile(file, []byte(postText), 0o600); err != nil {
		t.Fatal(err)
	}
	var a record
	n.MustOpJSON(t, &a, "topic", "new", fx.Name(t, "post"), "--post", file, "--json")
	t.Cleanup(func() { n.Op(t, "topic", "done", a.ID) })
	if a.ID == "" || a.Lead != "" {
		t.Fatalf("topic new --post: id %q lead %q, want an id and no lead", a.ID, a.Lead)
	}
	if rows := logRows(t, n, a.ID); len(rows) != 1 || rows[0].Kind != "message" || rows[0].ID != "post/"+a.ID || rows[0].Text != postText {
		t.Fatalf("log after --post: %+v, want one post/%s row with the post text", rows, a.ID)
	}
	b := newTopic(t, n, fx.Name(t, "newer"))

	first := fx.Name(t, "first")
	n.MustOp(t, "send", "chief", "--topic", a.ID, first+"\nstandin ctx 1000 4000 5000 200000\nstandin cache 5m")
	var lead string
	fx.Eventually(t, 30*time.Second, func() bool { lead = show(t, n, a.ID).Lead; return lead != "" })
	n.WaitState(t, lead, "idle")
	// reply waits for the lead's reply row of turn num and returns it; the rows of one lead run /1, /2, ... in order.
	var guid string
	reply := func(num int, containing string) logRow {
		var got logRow
		fx.Eventually(t, 30*time.Second, func() bool {
			for _, r := range logRows(t, n, a.ID) {
				parts := strings.Split(r.ID, "/")
				if len(parts) != 3 || parts[0] != "reply" || parts[2] != strconv.Itoa(num) {
					continue
				}
				if guid == "" {
					guid = parts[1]
				}
				if r.Kind == "message" && parts[1] == guid && r.FromSession == lead && strings.Contains(r.Text, containing) {
					got = r
					return true
				}
			}
			return false
		})
		return got
	}
	reply(1, postText)
	r2 := reply(2, first)
	reply2At, err := time.Parse(time.RFC3339Nano, r2.Time)
	if err != nil {
		t.Fatalf("reply/2 time %q: %v", r2.Time, err)
	}
	// The post is the lead's first input, from the operator that wrote it, ahead of the owner's send.
	hist := strings.Join(peeked(t, n, lead), "\n")
	pi, fi := strings.Index(hist, postText), strings.Index(hist, first)
	if pi < 0 || fi < pi || !strings.Contains(hist[:pi], "from=\"operator\"") {
		t.Fatalf("lead history lacks the post from the operator before %q:\n%s", first, hist)
	}
	fx.Eventually(t, 30*time.Second, func() bool {
		var doc struct {
			Topics []struct {
				ID        string `json:"id"`
				CreatedAt string `json:"created_at"`
				BumpedAt  string `json:"bumped_at"`
			} `json:"topics"`
		}
		n.MustOpJSON(t, &doc, "topic", "ls", "--json")
		var bumped, created time.Time
		for _, x := range doc.Topics {
			switch x.ID {
			case a.ID:
				bumped, _ = time.Parse(time.RFC3339Nano, x.BumpedAt)
			case b.ID:
				created, _ = time.Parse(time.RFC3339Nano, x.CreatedAt)
			}
		}
		if created.IsZero() {
			t.Fatalf("topic ls has no created_at for %s", b.ID)
		}
		return !bumped.Before(reply2At) && bumped.After(created)
	})

	// The cache clock runs for minutes, so the test moves the last cache turn back while the node is down.
	n.MustOp(t, "node", "down")
	path := filepath.Join(n.Home, ".op", "sessions", lead, "state.json")
	var state map[string]any
	if raw, err := os.ReadFile(path); err != nil || json.Unmarshal(raw, &state) != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	state["cache"].(map[string]any)["at"] = time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339Nano)
	raw, _ := json.Marshal(state)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := n.OpNoLogin(t, "node", "up"); r.Exit != 0 {
		t.Fatalf("node up: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	n.Op(t, "resume", lead)
	fx.Eventually(t, 30*time.Second, func() bool {
		row, ok := n.Ps(t, lead)
		return ok && row.State == "exited" && row.Reason == "hibernated"
	})

	n.MustOp(t, "send", "chief", "--topic", a.ID, "again")
	n.WaitState(t, lead, "idle")
	reply(3, "again")
	if peek := strings.Join(peeked(t, n, lead), "\n"); !strings.Contains(peek, first) {
		t.Fatalf("peek after the wake lacks %q:\n%s", first, peek)
	}

	// An ask by the lead (no turn of its own) moves the post up, and closing it sets bumped_at to closed_at.
	bumpedAt := func() (bumped, closed time.Time) {
		var doc struct {
			BumpedAt string `json:"bumped_at"`
			ClosedAt string `json:"closed_at"`
		}
		n.MustOpJSON(t, &doc, "topic", "show", a.ID, "--json")
		bumped, _ = time.Parse(time.RFC3339Nano, doc.BumpedAt)
		closed, _ = time.Parse(time.RFC3339Nano, doc.ClosedAt)
		return bumped, closed
	}
	beforeAsk, _ := bumpedAt()
	if r := n.AsClaim(t, lead, "ask", "Ship it?", "--no-forward"); r.Exit != 0 {
		t.Fatalf("ask: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	fx.Eventually(t, 30*time.Second, func() bool { b, _ := bumpedAt(); return b.After(beforeAsk) })
	n.MustOp(t, "topic", "done", a.ID)
	if bumped, closed := bumpedAt(); closed.IsZero() || !bumped.Equal(closed) {
		t.Fatalf("after done: bumped_at %s, closed_at %s, want equal", bumped, closed)
	}
}
