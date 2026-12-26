// Package attach holds the verb tests of internal/cli/attach.
package attach

// verb: attach
// owns: internal/cli/attach/, internal/session/attach.go, internal/session/viewers.go, internal/node/attach_linux.go, internal/node/detach_unix.go

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestAttachOK(t *testing.T) {
	// Serial: it writes a tool and a secret to the node's store, one file per node.
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	if r := op1.RunPty(t, "attach", name); r.Exit != 0 {
		t.Fatalf("attach: exit %d: %s", r.Exit, r.Stdout)
	}
	op1.WaitState(t, name, "idle")
	raw, err := os.ReadFile(filepath.Join(op1.Home, ".op", "sessions", name, "events.jsonl"))
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	var switches []string
	for _, line := range strings.Split(string(raw), "\n") {
		var ev struct{ Kind, Reason string }
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Kind == "switch" {
			switches = append(switches, ev.Reason)
		}
	}
	if got := strings.Join(switches, ","); got != "attach,detach" {
		t.Fatalf("switch events after an untouched detach = %q, want attach,detach\n%s", got, raw)
	}
	if row, ok := op1.Ps(t, name); !ok || row.State == "exited" {
		t.Fatalf("detach ended the session: %+v", row)
	}
	attachKeepsSecret(t, op1)
	attachAgy(t, op1)
	attachAgyTerminalStart(t, op1)
	attachTyped(t, op1, "claude")
	attachTyped(t, op1, "codex")
	attachTyped(t, op1, "pi")
}

// attachTyped: a turn typed in the terminal of a session whose tool keeps its own log reaches the transcript once, after
// the turn the harness ran before the attach, which is not copied again.
func attachTyped(t *testing.T, op1 *fx.Node, adapter string) {
	t.Helper()
	tool, name := fx.Name(t, adapter+"t"), fx.Name(t, adapter+"s")
	op1.AddTool(t, "local", tool, "--adapter", adapter, "--path", fx.Load(t).Standin)
	// The stand-in's terminal logs each line of standin-typed to the tool's own log as a typed turn.
	dir, pre, typed := t.TempDir(), fx.Name(t, "pre"), fx.Name(t, "typed")
	if err := os.WriteFile(filepath.Join(dir, "standin-typed"), []byte(typed+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	op1.MustOp(t, "start", "local", tool, "--dir", dir, "--name", name, "--", pre)
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	op1.WaitState(t, name, "idle")
	if r := op1.RunPty(t, "attach", name); r.Exit != 0 {
		t.Fatalf("attach %s: exit %d: %s", name, r.Exit, r.Stdout)
	}
	op1.WaitState(t, name, "idle")
	p := op1.Op(t, "peek", name, "-n", "60")
	if strings.Count(p.Stdout, "> "+pre+"\n") != 1 || strings.Count(p.Stdout, "> "+typed+"\n") != 1 || strings.Count(p.Stdout, "typed: "+typed) != 1 ||
		strings.Index(p.Stdout, "> "+typed) < strings.Index(p.Stdout, "> "+pre) {
		t.Fatalf("%s: after detach the transcript wants the headless turn, then the typed turn and its reply, once each: %s%s", adapter, p.Stdout, p.Stderr)
	}
}

func attachKeepsSecret(t *testing.T, op1 *fx.Node) {
	t.Helper()
	tool, secret, value := fx.Name(t, "att"), fx.Name(t, "optest-att-key"), fx.Name(t, "optest-fake-att")
	op1.AddTool(t, "local", tool, "--adapter", "claude", "--path", fx.Load(t).Standin)
	op1.AddSecret(t, secret, value)
	op1.MustOp(t, "tool", "config", "add", tool, "bound", "--secret", secret+"=env:OPTEST_ATT_KEY")
	name := fx.Name(t, "atts")
	op1.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name, "--config", "bound")
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	op1.WaitState(t, name, "idle")
	if r := op1.RunPty(t, "attach", name); r.Exit != 0 {
		t.Fatalf("attach: exit %d: %s", r.Exit, r.Stdout)
	}
	op1.WaitState(t, name, "idle")
	op1.MustOp(t, "send", name, "standin env-digest OPTEST_ATT_KEY")
	op1.WaitState(t, name, "idle")
	sum := sha256.Sum256([]byte(value))
	if p := op1.Op(t, "peek", name, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, "env:OPTEST_ATT_KEY:"+hex.EncodeToString(sum[:])) {
		t.Fatalf("the session lost its configuration secret across attach and detach: exit %d: %s", p.Exit, p.Stdout)
	}
}

// attachAgy verifies terminal attach/detach on an agy session waits through queued turns and preserves history.
func attachAgy(t *testing.T, op1 *fx.Node) {
	t.Helper()
	tool, name := fx.Name(t, "agya"), fx.Name(t, "agys")
	token1, token2 := fx.Name(t, "preatt1"), fx.Name(t, "preatt2")
	fifo1, fifo2 := fx.MkFIFO(t, "", "att1"), fx.MkFIFO(t, "", "att2")
	release := func(p string) {
		f, err := os.OpenFile(p, os.O_WRONLY, 0)
		if err != nil {
			t.Fatalf("release %s: %v", p, err)
		}
		f.Close()
	}
	op1.AddTool(t, "local", tool, "--adapter", "agy", "--path", fx.Load(t).Standin)
	// The stand-in's terminal logs each line of standin-typed as a typed turn; the detach copies it.
	dir, typed := t.TempDir(), fx.Name(t, "typed")
	if err := os.WriteFile(filepath.Join(dir, "standin-typed"), []byte(typed+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	op1.MustOp(t, "start", "local", tool, "--dir", dir, "--name", name, "--", token1+"\nstandin hold "+fifo1)
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	op1.WaitState(t, name, "busy")
	op1.MustOp(t, "send", name, token2+"\nstandin hold "+fifo2)

	attDone := make(chan fx.Result, 1)
	go func() { attDone <- op1.RunPty(t, "attach", name) }()
	release(fifo1)
	outPath := filepath.Join(op1.Home, ".op", "sessions", name, "out.jsonl")
	fx.Eventually(t, 15*time.Second, func() bool {
		b, err := os.ReadFile(outPath)
		return err == nil && strings.Contains(string(b), token2)
	})
	select {
	case r := <-attDone:
		t.Fatalf("attach returned before queued turn2 finished: exit %d: %s", r.Exit, r.Stdout)
	default:
	}
	release(fifo2)
	if r := <-attDone; r.Exit != 0 {
		t.Fatalf("attach agy: exit %d: %s", r.Exit, r.Stdout)
	}
	if row, ok := op1.Ps(t, name); !ok || row.State == "exited" {
		t.Fatalf("detach ended the agy session: %+v", row)
	}
	op1.WaitState(t, name, "idle")
	op1.MustOp(t, "send", name, "standin recall")
	op1.MustOp(t, "wait", name, "--timeout", "15s")
	p := op1.Op(t, "peek", name, "-n", "60")
	count := func(s string) int { return strings.Count(p.Stdout, s) }
	if count("> "+token1+"\n") != 1 || count("> "+typed+"\n") != 1 || count("typed: "+typed) != 1 || count("tool output") != 0 {
		t.Fatalf("after detach the transcript wants the headless turn and the typed turn once each, and no tool output: %s", p.Stdout)
	}
	if strings.Index(p.Stdout, "> "+typed) > strings.Index(p.Stdout, "recall:") {
		t.Fatalf("the typed turn comes after the next headless turn: %s", p.Stdout)
	}
	for _, line := range strings.Split(p.Stdout, "\n") {
		if p.Exit == 0 && strings.Contains(line, "recall:") && strings.Contains(line, token1) && strings.Contains(line, token2) {
			return
		}
	}
	t.Fatalf("post-detach recall missing %q or %q: exit %d: %s%s", token1, token2, p.Exit, p.Stdout, p.Stderr)
}

// evidence: toHeadless holds the Manager lock for up to 5s after an untouched terminal, so other calls stall.
func TestAttachDetachDoesNotStallPs(t *testing.T) {
	op1 := fx.Load(t).Node(0)
	tool, name := fx.Name(t, "pit"), fx.Name(t, "pis")
	op1.AddTool(t, "local", tool, "--adapter", "pi", "--path", fx.Load(t).Standin)
	op1.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name)
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	op1.WaitState(t, name, "idle")
	done := make(chan struct{})
	go func() {
		defer close(done)
		op1.RunPty(t, "attach", name)
	}()
	var worst time.Duration
	for polling := true; polling; {
		select {
		case <-done:
			polling = false
		default:
			start := time.Now()
			op1.Op(t, "ps", "local", "--json")
			if d := time.Since(start); d > worst {
				worst = d
			}
		}
	}
	t.Logf("slowest ps during attach+detach: %v", worst)
	if worst > 2*time.Second {
		t.Fatalf("ps blocked for %v while the session switched back to headless", worst)
	}
}

// attachAgyTerminalStart: an agy session started in its terminal has no conversation the node knows. Leaving the
// terminal adopts the one it made, so Chat shows its turns and the next terminal continues it.
func attachAgyTerminalStart(t *testing.T, op1 *fx.Node) {
	t.Helper()
	tool, name := fx.Name(t, "agyt"), fx.Name(t, "agyts")
	op1.AddTool(t, "local", tool, "--adapter", "agy", "--path", fx.Load(t).Standin)
	dir, typed := t.TempDir(), fx.Name(t, "ttyped")
	if err := os.WriteFile(filepath.Join(dir, "standin-typed"), []byte(typed+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	op1.MustOp(t, "start", "local", tool, "--dir", dir, "--name", name, "--terminal")
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	// Each terminal launch of the stand-in logs the typed line once more into the conversation it runs.
	for want := 1; want <= 2; want++ {
		if r := op1.RunPty(t, "attach", name); r.Exit != 0 {
			t.Fatalf("attach %s (%d): exit %d: %s", name, want, r.Exit, r.Stdout)
		}
		op1.WaitState(t, name, "idle")
		p := op1.Op(t, "peek", name, "-n", "60")
		if got := strings.Count(p.Stdout, "> "+typed+"\n"); got != want {
			t.Fatalf("after terminal %d the transcript holds the typed turn %d times, want %d: %s%s", want, got, want, p.Stdout, p.Stderr)
		}
	}
}
