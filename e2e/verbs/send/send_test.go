// Package send holds the verb tests of internal/cli/send.
package send

// verb: send
// owns: internal/cli/send/session_send.go, internal/session/send.go, internal/cli/send/send_outbox.go, internal/session/deliver.go, internal/session/wrap.go, internal/session/held.go, internal/authz/message.go, internal/authz/pairs.go

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestSendOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	w := op2.Session(t)
	target := op2.Name + "/" + w
	op1.MustOp(t, "send", target, "ping")
	want := `from="` + op1.Name + `/operator" role="chief"`
	fx.Eventually(t, 30*time.Second, func() bool {
		r := op2.Op(t, "peek", w, "-n", "200")
		return r.Exit == 0 && strings.Contains(r.Stdout, want)
	})

	// The node's own name delivers like the bare name.
	op2.MustOp(t, "send", target, "own-name")
	fx.Eventually(t, 30*time.Second, func() bool {
		r := op2.Op(t, "peek", w, "-n", "200")
		return r.Exit == 0 && strings.Contains(r.Stdout, "own-name")
	})

	// A bare name not held on op1 is found on the mesh (op2 only holds it).
	var sent struct {
		Target string `json:"target"`
	}
	op1.MustOpJSON(t, &sent, "send", w, "bare-remote", "--json")
	if sent.Target != target {
		t.Fatalf("bare send went to %q, want %q", sent.Target, target)
	}
	fx.Eventually(t, 30*time.Second, func() bool {
		p := op2.Op(t, "peek", w, "-n", "200")
		return p.Exit == 0 && strings.Contains(p.Stdout, "bare-remote")
	})

	// A name held on a node and on op2 delivers on the node itself; the exact forms deliver where they say. A start
	// refuses a name a peer holds, so the node holds it before it joins the mesh.
	both := fx.Name(t, "both")
	p := f.StartNode(t, "op4", fx.NoJoin())
	p.MustOp(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", both)
	op2.MustOp(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", both)
	t.Cleanup(func() { op2.Op(t, "kill", both) })
	joinLate(t, f, p)
	for _, c := range []struct{ to, token string }{
		{both, "local-first"},
		{"local/" + both, "local-exact"},
		{p.Name + "/" + both, "own-exact"},
	} {
		p.MustOp(t, "send", c.to, c.token)
		fx.Eventually(t, 30*time.Second, func() bool {
			q := p.Op(t, "peek", both, "-n", "200")
			return q.Exit == 0 && strings.Contains(q.Stdout, c.token)
		})
	}
	// A tag:op peer is capped to worker on the tailnet and an unpaired worker is refused, so there the chief sends.
	sender := p
	if f.Tailscale() {
		sender = op1
	}
	sender.MustOp(t, "send", op2.Name+"/"+both, "remote-exact")
	fx.Eventually(t, 30*time.Second, func() bool {
		p := op2.Op(t, "peek", both, "-n", "200")
		return p.Exit == 0 && strings.Contains(p.Stdout, "remote-exact")
	})

	// An attached image goes through the same send: the node checks and stores it (session/image.go).
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(t.TempDir(), "pic.png")
	if err := os.WriteFile(img, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	op1.MustOp(t, "send", target, "with a picture", "--image", img)
	fx.Eventually(t, 30*time.Second, func() bool {
		r := op2.Op(t, "peek", w, "-n", "200")
		return r.Exit == 0 && strings.Contains(r.Stdout, "with a picture")
	})

	// A line that starts with / reaches the tool as typed; Pi handles it with no turn, agy refuses the commands it answers itself, and Codex cannot carry it.
	slashClaude(t, op1, op2)
	slashPi(t, op1)
	slashAgy(t, op1)
	sendAgySequential(t, op1)
	slashTerminal(t, op1)
	slashUnsupported(t, op1)
}

// TestSendDelivery is the delivery rule: the human, a chief, a topic's lead (to a worker of its topic), a peer chief, a worker in the
// same topic and a worker paired with the target are delivered; an unrelated worker is refused with 13.
//
// evidence: owner J, the delivery rule.
func TestSendDelivery(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)

	var topicOut struct {
		ID   string `json:"id"`
		Lead string `json:"lead"`
	}
	op1.MustOpJSON(t, &topicOut, "topic", "new", fx.Name(t, "delivery"), "--json")
	t.Cleanup(func() { op1.Op(t, "topic", "done", topicOut.ID) })

	inTopic1 := op1.Session(t, fx.Flags("--topic", topicOut.ID))
	inTopic2 := op1.Session(t, fx.Flags("--topic", topicOut.ID))
	paired1, paired2 := op1.Session(t), op1.Session(t)
	op1.MustOp(t, "pair", "add", paired1, paired2)
	stranger := op1.Session(t)
	remote := fx.Name(t, "xnode")
	op1.MustOp(t, "start", op2.Name, "claude", "--dir", t.TempDir(), "--name", remote, "--topic", topicOut.ID)
	t.Cleanup(func() { op2.Op(t, "kill", remote) })

	rows := []struct {
		name   string
		node   *fx.Node
		sender string // "" is the operator login
		target *fx.Node
		to     string // the target worker
		peer   bool
		want   int
	}{
		{"human", op1, "", op1, op1.Session(t), false, 0},
		{"chief", op1, "chief", op1, op1.Session(t), false, 0},
		{"lead", op1, topicOut.Lead, op1, inTopic2, false, 0},
		{"same-topic worker", op1, inTopic1, op1, inTopic2, false, 0},
		{"chief-paired worker", op1, paired1, op1, paired2, false, 0},
		{"cross-node same-topic worker", op1, inTopic1, op2, remote, true, 0},
		{"unrelated worker", op1, stranger, op1, op1.Session(t), false, 13},
		{"peer chief", op1, "chief", op2, op2.Session(t), true, 0},
	}
	for i, row := range rows {
		token := fmt.Sprintf("delivery-%s-%d", fx.Name(t, "tok"), i)
		target := row.to
		if row.peer {
			target = row.target.Name + "/" + row.to
		}
		var res fx.Result
		if row.sender == "" {
			res = row.node.Op(t, "send", target, token)
		} else {
			res = row.node.AsWorker(t, row.sender, "send", target, token)
		}
		if res.Exit != row.want {
			t.Errorf("%s: exit %d, want %d: %s%s", row.name, res.Exit, row.want, res.Stdout, res.Stderr)
			continue
		}
		if row.want != 0 {
			if peek := row.target.Op(t, "peek", row.to, "-n", "200"); strings.Contains(peek.Stdout, token) {
				t.Errorf("%s: a refused message is in the target's transcript", row.name)
			}
			continue
		}
		fx.Eventually(t, 30*time.Second, func() bool {
			var doc struct {
				Lines []string `json:"lines"`
			}
			p := row.target.Op(t, "peek", row.to, "-n", "200", "--json")
			if p.Exit != 0 || json.Unmarshal([]byte(p.Stdout), &doc) != nil {
				return false
			}
			text := strings.Join(doc.Lines, "\n")
			if row.name == "chief-paired worker" && strings.Contains(text, token) {
				tag := regexp.MustCompile(`<op-message-[^>]*>`).FindString(text)
				if !strings.Contains(tag, `from="local/`+paired1+`"`) || !strings.Contains(tag, `role="worker"`) ||
					strings.Contains(tag, " trace=") || strings.Contains(tag, " node=") {
					return false
				}
			}
			return strings.Contains(text, token)
		})
	}

	// A send to a stopped session: the topic's lead resumes it and delivers; a paired worker gets 11 and resumes nothing.
	for _, n := range []string{inTopic2, paired2} {
		op1.MustOp(t, "stop", n)
		op1.WaitState(t, n, "exited")
	}
	if r := op1.AsWorker(t, paired1, "send", paired2, "no-revive"); r.Exit != 11 {
		t.Fatalf("paired worker send to a stopped peer: exit %d, want 11: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if row, _ := op1.Ps(t, paired2); row.State != "exited" {
		t.Fatalf("paired peer is %q after a worker's send, want exited", row.State)
	}
	revive := fx.Name(t, "revive")
	r := op1.MustAsWorker(t, topicOut.Lead, "send", inTopic2, revive, "--json")
	var sent struct {
		Resumed bool `json:"resumed"`
	}
	r.JSON(t, &sent)
	if !sent.Resumed {
		t.Fatalf("lead send did not report resumed: %s", r.Stdout)
	}
	fx.Eventually(t, 30*time.Second, func() bool {
		p := op1.Op(t, "peek", inTopic2, "-n", "200")
		return p.Exit == 0 && strings.Contains(p.Stdout, revive)
	})
}

// joinLate joins a node started with fx.NoJoin to the run's mesh, once its sessions exist, and waits until op1 sees it online.
func joinLate(t *testing.T, f *fx.Fixture, n *fx.Node) {
	t.Helper()
	if f.Tailscale() {
		n.MustOpStdin(t, fx.JoinKey(t)+"\n", "node", "join", "--key-stdin", "--name", n.Name)
	} else {
		n.MustOp(t, "node", "join", "--loop", filepath.Join(fx.Root(), "net"), "--name", n.Name)
	}
	fx.Eventually(t, 90*time.Second, func() bool {
		r := f.Node(0).Op(t, "node", "ls", "--json")
		return r.Exit == 0 && strings.Contains(r.Stdout, n.Name)
	})
}

// slashSession adds a stand-in tool of the adapter and starts a session on it.
func slashSession(t *testing.T, n *fx.Node, adapter, dir string, args ...string) string {
	t.Helper()
	tool, name := fx.Name(t, "stool"), fx.Name(t, "sslash")
	n.AddTool(t, append([]string{"local", tool, "--adapter", adapter, "--path", fx.Load(t).Standin}, args...)...)
	n.MustOp(t, "start", "local", tool, "--dir", dir, "--name", name)
	t.Cleanup(func() { n.Op(t, "kill", name) })
	return name
}

func slashClaude(t *testing.T, op1, op2 *fx.Node) {
	t.Run("ClaudeSlash", func(t *testing.T) {
		w := op2.Session(t)
		op2.WaitState(t, w, "idle")
		line := "/fixture-skill  two words  "
		op1.MustOp(t, "send", op2.Name+"/"+w, line)
		fx.Eventually(t, 30*time.Second, func() bool {
			var doc struct {
				Reply string `json:"reply"`
			}
			r := op2.Op(t, "wait", w, "--json", "--timeout", "5s")
			return r.Exit == 0 && json.Unmarshal([]byte(r.Stdout), &doc) == nil && strings.Contains(doc.Reply, strconv.Quote(line))
		})
	})
}

func slashPi(t *testing.T, op1 *fx.Node) {
	t.Run("PiSlash", func(t *testing.T) {
		dir := t.TempDir()
		w := slashSession(t, op1, "pi", dir)
		op1.WaitState(t, w, "idle")
		line := "/fixture:command  two words  "
		op1.MustOpStdin(t, line, "send", "local/"+w, "-")
		fx.Eventually(t, 30*time.Second, func() bool {
			b, err := os.ReadFile(filepath.Join(dir, "pi-slash"))
			return err == nil && string(b) == line
		})
		var doc struct {
			Outcome string `json:"outcome"`
			State   string `json:"state"`
		}
		op1.MustOpJSON(t, &doc, "wait", w, "--json", "--timeout", "30s")
		if doc.Outcome != "answered" || doc.State != "idle" {
			t.Fatalf("wait: outcome %q state %q, want answered and idle", doc.Outcome, doc.State)
		}
	})
}

func slashAgy(t *testing.T, op1 *fx.Node) {
	t.Run("AgySlash", func(t *testing.T) {
		w := slashSession(t, op1, "agy", t.TempDir())
		op1.WaitState(t, w, "idle")
		line := "/fixture-skill  two words"
		op1.MustOp(t, "send", "local/"+w, line)
		var doc struct {
			Reply string `json:"reply"`
		}
		op1.MustOpJSON(t, &doc, "wait", w, "--json", "--timeout", "30s")
		if !strings.Contains(doc.Reply, "echo: "+line) {
			t.Fatalf("reply %q, want echo: %s", doc.Reply, line)
		}
		if p := op1.MustOp(t, "peek", w, "-n", "200"); !strings.Contains(p.Stdout, "> "+line) {
			t.Fatalf("peek: want a user entry %q: %s", "> "+line, p.Stdout)
		}
		var list struct{ Commands []struct{ Name string } }
		op1.MustOpJSON(t, &list, "slash", w, "--list", "--json")
		names := map[string]bool{}
		for _, c := range list.Commands {
			names[c.Name] = true
		}
		if names["cancel"] || !names["stop"] || !names["clear"] {
			t.Fatalf("slash --list: want stop and clear and no cancel for agy: %+v", list.Commands)
		}

		// agy refuses /clear on its input, so op starts it again on a new conversation.
		recall := func() string {
			op1.MustOp(t, "send", "local/"+w, "standin recall")
			var d struct{ Reply string }
			op1.MustOpJSON(t, &d, "wait", w, "--json", "--timeout", "30s")
			return strings.TrimSpace(d.Reply)
		}
		op1.MustOp(t, "send", "local/"+w, "/clear")
		if s := op1.MustOp(t, "stats", w, "--json"); strings.Contains(s.Stdout, `"context"`) || strings.Contains(s.Stdout, `"tier":"1h"`) {
			t.Fatalf("stats after /clear: want no context and no cache tier: %s", s.Stdout)
		}
		if r := recall(); r != "recall:" {
			t.Fatalf("recall after send /clear = %q, want no earlier line", r)
		}
		var tr struct{ Entries []struct{ Kind, Text string } }
		op1.PipeRPC(t, "transcript", map[string]any{"name": w}, &tr)
		marker := false
		for _, e := range tr.Entries {
			marker = marker || (e.Kind == "marker" && e.Text == "/clear")
			if strings.Contains(e.Text, "echo: /clear") {
				t.Fatalf("transcript: /clear reached agy: %+v", tr.Entries)
			}
		}
		if !marker {
			t.Fatalf("transcript: want a /clear marker: %+v", tr.Entries)
		}
		op1.MustOp(t, "send", "local/"+w, "standin prompt-has Report to chief")
		op1.MustOpJSON(t, &doc, "wait", w, "--json", "--timeout", "30s")
		if doc.Reply != "prompt:yes" {
			t.Fatalf("prompt-has after /clear = %q, want prompt:yes", doc.Reply)
		}
		op1.MustOp(t, "slash", w, "/clear")
		if r := recall(); r != "recall:" {
			t.Fatalf("recall after slash /clear = %q, want no earlier line", r)
		}
	})
}

func sendAgySequential(t *testing.T, op1 *fx.Node) {
	t.Run("AgySequential", func(t *testing.T) {
		w := slashSession(t, op1, "agy", t.TempDir())
		op1.WaitState(t, w, "idle")
		sessDir := filepath.Join(op1.Home, ".op", "sessions", w)
		fifo1, fifo2 := fx.MkFIFO(t, "", "hold1"), fx.MkFIFO(t, "", "hold2")
		release := func(p string) {
			f, err := os.OpenFile(p, os.O_WRONLY, 0)
			if err != nil {
				t.Fatalf("release %s: %v", p, err)
			}
			f.Close()
		}
		op1.MustOp(t, "send", "local/"+w, "turn1\nstandin hold "+fifo1)
		op1.WaitState(t, w, "busy")

		var sent struct {
			StateBefore string `json:"state_before"`
			StateAfter  string `json:"state_after"`
			Queued      bool   `json:"queued"`
		}
		op1.MustOpJSON(t, &sent, "send", "local/"+w, "turn2\nstandin hold "+fifo2, "--json")
		if sent.StateBefore != "busy" || sent.StateAfter != "busy" || sent.Queued {
			t.Fatalf("mid-turn send = %+v, want busy->busy queued=false", sent)
		}
		inboxMsg := filepath.Join(sessDir, "inbox", "m-000002.json")
		if _, err := os.Stat(inboxMsg); err != nil {
			t.Fatalf("m-000002.json not in inbox: %v", err)
		}
		if out, _ := os.ReadFile(filepath.Join(sessDir, "out.jsonl")); strings.Contains(string(out), "turn2") {
			t.Fatalf("out.jsonl echoed turn2 mid-turn:\n%s", out)
		}
		waitDone := make(chan fx.Result, 1)
		go func() { waitDone <- op1.Op(t, "wait", w, "--json", "--timeout", "15s") }()
		release(fifo1)

		var outStr string
		fx.Eventually(t, 15*time.Second, func() bool {
			_, err := os.Stat(inboxMsg)
			b, rerr := os.ReadFile(filepath.Join(sessDir, "out.jsonl"))
			outStr = string(b)
			return os.IsNotExist(err) && rerr == nil && strings.Contains(outStr, `"type":"op_user"`) && strings.Contains(outStr, "turn2")
		})
		if _, err := os.Stat(filepath.Join(sessDir, "sent", "m-000002.json")); err != nil {
			t.Fatalf("m-000002.json not in sent: %v", err)
		}
		if rIdx, uIdx := strings.Index(outStr, `"event":"result"`), strings.Index(outStr, "turn2"); rIdx < 0 || uIdx < rIdx {
			t.Fatalf("turn2 op_user (%d) before turn 1 result (%d)", uIdx, rIdx)
		}
		select {
		case r := <-waitDone:
			t.Fatalf("wait returned before turn2 finished: exit %d %s", r.Exit, r.Stdout)
		default:
		}
		evRaw, _ := os.ReadFile(filepath.Join(sessDir, "events.jsonl"))
		sawBusy, sawTurn1 := false, false
		for _, line := range strings.Split(string(evRaw), "\n") {
			var ev struct {
				Kind, State string
				Turn        int
			}
			if json.Unmarshal([]byte(line), &ev) == nil {
				if ev.Kind == "state" && ev.State == "busy" {
					sawBusy = true
				} else if sawBusy && ev.Kind == "state" && ev.State == "idle" {
					t.Fatalf("false idle state event between queued turns:\n%s", evRaw)
				}
				sawTurn1 = sawTurn1 || (ev.Kind == "turn" && ev.Turn == 1)
			}
		}
		if !sawTurn1 {
			t.Fatalf("events.jsonl missing turn 1:\n%s", evRaw)
		}
		release(fifo2)
		wr := <-waitDone
		var wdoc struct{ Reply string }
		if wr.Exit != 0 || json.Unmarshal([]byte(wr.Stdout), &wdoc) != nil || !strings.Contains(wdoc.Reply, "echo: turn2") {
			t.Fatalf("wait after turn2: exit %d reply %q: %s%s", wr.Exit, wdoc.Reply, wr.Stdout, wr.Stderr)
		}
		var trDoc struct{ Entries []struct{ Kind, Text string } }
		op1.PipeRPC(t, "transcript", map[string]any{"name": w}, &trDoc)
		want, pos := [][2]string{{"user", "turn1"}, {"assistant", "echo: turn1"}, {"user", "turn2"}, {"assistant", "echo: turn2"}}, 0
		for _, e := range trDoc.Entries {
			if pos < len(want) && e.Kind == want[pos][0] && strings.Contains(e.Text, want[pos][1]) {
				pos++
			}
		}
		if pos != len(want) {
			t.Fatalf("transcript order matched %d/%d: %+v", pos, len(want), trDoc.Entries)
		}
	})
}

func slashTerminal(t *testing.T, op1 *fx.Node) {
	t.Run("TerminalSlash", func(t *testing.T) {
		w := slashSession(t, op1, "terminal", t.TempDir(), "--arg", "term")
		fx.Eventually(t, 30*time.Second, func() bool {
			r := op1.Op(t, "peek", w, "-n", "200")
			return r.Exit == 0 && strings.Contains(r.Stdout, "standin-term ready")
		})
		op1.MustOp(t, "send", "local/"+w, "/fixture:Echo  two words")
		fx.Eventually(t, 30*time.Second, func() bool {
			r := op1.Op(t, "peek", w, "-n", "200")
			return r.Exit == 0 && strings.Contains(r.Stdout, "standin-term got: /fixture:Echo  two words")
		})
	})
}

func slashUnsupported(t *testing.T, op1 *fx.Node) {
	for _, c := range []struct{ name, adapter, reason, line, hint string }{
		{"AgySlashUnsupported", "agy", "/usage cannot run in an agy-stream-json session", "/usage", "agy -p /usage"},
		{"CodexSlashUnsupported", "codex", "codex-app-server does not support slash commands", "/review", "op attach local/{w}"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := slashSession(t, op1, c.adapter, t.TempDir())
			op1.WaitState(t, w, "idle")
			r := op1.Op(t, "send", "local/"+w, c.line)
			out, hint := r.Stdout+r.Stderr, strings.ReplaceAll(c.hint, "{w}", w)
			if r.Exit != 1 || !strings.Contains(out, c.reason) || !strings.Contains(out, hint) {
				t.Fatalf("send %s: exit %d, want 1 with %q and %q: %s", c.line, r.Exit, c.reason, hint, out)
			}
			op1.WaitState(t, w, "idle")
		})
	}
}
