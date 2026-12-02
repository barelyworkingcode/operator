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
	if r := op1.Op(t, "send", target, "ping"); r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	want := `from="` + op1.Name + `/operator" role="chief"`
	fx.Eventually(t, 30*time.Second, func() bool {
		r := op2.Op(t, "peek", w, "-n", "200")
		return r.Exit == 0 && strings.Contains(r.Stdout, want)
	})

	// The node's own name delivers like the bare name.
	if r := op2.Op(t, "send", target, "own-name"); r.Exit != 0 {
		t.Fatalf("send %s on its own node: exit %d: %s%s", target, r.Exit, r.Stdout, r.Stderr)
	}
	fx.Eventually(t, 30*time.Second, func() bool {
		r := op2.Op(t, "peek", w, "-n", "200")
		return r.Exit == 0 && strings.Contains(r.Stdout, "own-name")
	})

	// A bare name not held on op1 is found on the mesh (op2 only holds it).
	var sent struct {
		Target string `json:"target"`
	}
	r := op1.Op(t, "send", w, "bare-remote", "--json")
	if r.Exit != 0 {
		t.Fatalf("send %s by the bare name: exit %d: %s%s", w, r.Exit, r.Stdout, r.Stderr)
	}
	r.JSON(t, &sent)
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
	if r := p.Op(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", both); r.Exit != 0 {
		t.Fatalf("start %s on %s: exit %d: %s%s", both, p.Name, r.Exit, r.Stdout, r.Stderr)
	}
	if r := op2.Op(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", both); r.Exit != 0 {
		t.Fatalf("start %s on %s: exit %d: %s%s", both, op2.Name, r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op2.Op(t, "kill", both) })
	joinLate(t, f, p)
	for _, c := range []struct{ to, token string }{
		{both, "local-first"},
		{"local/" + both, "local-exact"},
		{p.Name + "/" + both, "own-exact"},
	} {
		if r := p.Op(t, "send", c.to, c.token); r.Exit != 0 {
			t.Fatalf("send %s: exit %d: %s%s", c.to, r.Exit, r.Stdout, r.Stderr)
		}
		fx.Eventually(t, 30*time.Second, func() bool {
			q := p.Op(t, "peek", both, "-n", "200")
			return q.Exit == 0 && strings.Contains(q.Stdout, c.token)
		})
	}
	if r := p.Op(t, "send", op2.Name+"/"+both, "remote-exact"); r.Exit != 0 {
		t.Fatalf("send %s/%s: exit %d: %s%s", op2.Name, both, r.Exit, r.Stdout, r.Stderr)
	}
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
	if r := op1.Op(t, "send", target, "with a picture", "--image", img); r.Exit != 0 {
		t.Fatalf("send --image: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	fx.Eventually(t, 30*time.Second, func() bool {
		r := op2.Op(t, "peek", w, "-n", "200")
		return r.Exit == 0 && strings.Contains(r.Stdout, "with a picture")
	})

	// A line that starts with / reaches the tool as typed; Pi handles it with no turn, agy refuses the commands it answers itself, and Codex cannot carry it.
	slashClaude(t, op1, op2)
	slashPi(t, op1)
	slashAgy(t, op1)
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
	r := op1.Op(t, "topic", "new", fx.Name(t, "delivery"), "--json")
	if r.Exit != 0 {
		t.Fatalf("topic new: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r.JSON(t, &topicOut)
	t.Cleanup(func() { op1.Op(t, "topic", "done", topicOut.ID) })

	inTopic1 := op1.Session(t, fx.Flags("--topic", topicOut.ID))
	inTopic2 := op1.Session(t, fx.Flags("--topic", topicOut.ID))
	paired1, paired2 := op1.Session(t), op1.Session(t)
	if r := op1.Op(t, "pair", "add", paired1, paired2); r.Exit != 0 {
		t.Fatalf("pair: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	stranger := op1.Session(t)
	remote := fx.Name(t, "xnode")
	if r := op1.Op(t, "start", op2.Name, "claude", "--dir", t.TempDir(), "--name", remote, "--topic", topicOut.ID); r.Exit != 0 {
		t.Fatalf("start on %s into the topic: exit %d: %s%s", op2.Name, r.Exit, r.Stdout, r.Stderr)
	}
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
		if r := op1.Op(t, "stop", n); r.Exit != 0 {
			t.Fatalf("stop %s: exit %d: %s%s", n, r.Exit, r.Stdout, r.Stderr)
		}
		op1.WaitState(t, n, "exited")
	}
	if r := op1.AsWorker(t, paired1, "send", paired2, "no-revive"); r.Exit != 11 {
		t.Fatalf("paired worker send to a stopped peer: exit %d, want 11: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if row, _ := op1.Ps(t, paired2); row.State != "exited" {
		t.Fatalf("paired peer is %q after a worker's send, want exited", row.State)
	}
	revive := fx.Name(t, "revive")
	r = op1.AsWorker(t, topicOut.Lead, "send", inTopic2, revive, "--json")
	if r.Exit != 0 {
		t.Fatalf("lead send to a stopped worker: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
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
		if r := n.OpStdin(t, fx.JoinKey(t)+"\n", "node", "join", "--key-stdin", "--name", n.Name); r.Exit != 0 {
			t.Fatalf("join %s: exit %d: %s%s", n.Name, r.Exit, r.Stdout, r.Stderr)
		}
	} else if r := n.Op(t, "node", "join", "--loop", filepath.Join(fx.Root(), "net"), "--name", n.Name); r.Exit != 0 {
		t.Fatalf("join %s: exit %d: %s%s", n.Name, r.Exit, r.Stdout, r.Stderr)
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
	add := append([]string{"tool", "add", "local", tool, "--adapter", adapter, "--path", fx.Load(t).Standin}, args...)
	if r := n.Op(t, add...); r.Exit != 0 {
		t.Fatalf("tool add %s: exit %d: %s%s", adapter, r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "tool", "rm", "local", tool) })
	if r := n.Op(t, "start", "local", tool, "--dir", dir, "--name", name); r.Exit != 0 {
		t.Fatalf("start %s: exit %d: %s%s", adapter, r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "kill", name) })
	return name
}

func slashClaude(t *testing.T, op1, op2 *fx.Node) {
	t.Run("ClaudeSlash", func(t *testing.T) {
		w := op2.Session(t)
		op2.WaitState(t, w, "idle")
		line := "/fixture-skill  two words  "
		if r := op1.Op(t, "send", op2.Name+"/"+w, line); r.Exit != 0 {
			t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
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
		if r := op1.OpStdin(t, line, "send", "local/"+w, "-"); r.Exit != 0 {
			t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		fx.Eventually(t, 30*time.Second, func() bool {
			b, err := os.ReadFile(filepath.Join(dir, "pi-slash"))
			return err == nil && string(b) == line
		})
		var doc struct {
			Outcome string `json:"outcome"`
			State   string `json:"state"`
		}
		r := op1.Op(t, "wait", w, "--json", "--timeout", "30s")
		if r.Exit != 0 {
			t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		r.JSON(t, &doc)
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
		if r := op1.Op(t, "send", "local/"+w, line); r.Exit != 0 {
			t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var doc struct {
			Reply string `json:"reply"`
		}
		r := op1.Op(t, "wait", w, "--json", "--timeout", "30s")
		if r.Exit != 0 {
			t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		r.JSON(t, &doc)
		if !strings.Contains(doc.Reply, "echo: "+line) {
			t.Fatalf("reply %q, want echo: %s", doc.Reply, line)
		}
		if p := op1.Op(t, "peek", w, "-n", "200"); p.Exit != 0 || !strings.Contains(p.Stdout, "> "+line) {
			t.Fatalf("peek: exit %d, want a user entry %q: %s", p.Exit, "> "+line, p.Stdout)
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
		if r := op1.Op(t, "send", "local/"+w, "/fixture:Echo  two words"); r.Exit != 0 {
			t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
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
