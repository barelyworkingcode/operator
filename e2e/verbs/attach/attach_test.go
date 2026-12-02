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
}

func attachKeepsSecret(t *testing.T, op1 *fx.Node) {
	t.Helper()
	tool, secret, value := fx.Name(t, "att"), fx.Name(t, "optest-att-key"), fx.Name(t, "optest-fake-att")
	if r := op1.Op(t, "tool", "add", "local", tool, "--adapter", "claude", "--path", fx.Load(t).Standin); r.Exit != 0 {
		t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", tool) })
	t.Cleanup(func() { op1.Op(t, "secret", "rm", secret, "--yes") })
	if r := op1.OpStdin(t, value+"\n", "secret", "add", secret); r.Exit != 0 {
		t.Fatalf("secret add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "tool", "config", "add", tool, "bound", "--secret", secret+"=env:OPTEST_ATT_KEY"); r.Exit != 0 {
		t.Fatalf("config add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	name := fx.Name(t, "atts")
	if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name, "--config", "bound"); r.Exit != 0 {
		t.Fatalf("start --config: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	op1.WaitState(t, name, "idle")
	if r := op1.RunPty(t, "attach", name); r.Exit != 0 {
		t.Fatalf("attach: exit %d: %s", r.Exit, r.Stdout)
	}
	op1.WaitState(t, name, "idle")
	if r := op1.Op(t, "send", name, "standin env-digest OPTEST_ATT_KEY"); r.Exit != 0 {
		t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op1.WaitState(t, name, "idle")
	sum := sha256.Sum256([]byte(value))
	if p := op1.Op(t, "peek", name, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, "env:OPTEST_ATT_KEY:"+hex.EncodeToString(sum[:])) {
		t.Fatalf("the session lost its configuration secret across attach and detach: exit %d: %s", p.Exit, p.Stdout)
	}
}

// attachAgy verifies terminal attach/detach on an agy session leaves it running and preserves pre-attach history.
func attachAgy(t *testing.T, op1 *fx.Node) {
	t.Helper()
	tool, name, token := fx.Name(t, "agya"), fx.Name(t, "agys"), fx.Name(t, "preatt")
	if r := op1.Op(t, "tool", "add", "local", tool, "--adapter", "agy", "--path", fx.Load(t).Standin); r.Exit != 0 {
		t.Fatalf("tool add agy: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", tool) })
	if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name, "--", token); r.Exit != 0 {
		t.Fatalf("start agy: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	if r := op1.Op(t, "wait", name, "--timeout", "15s"); r.Exit != 0 {
		t.Fatalf("wait pre-attach: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.RunPty(t, "attach", name); r.Exit != 0 {
		t.Fatalf("attach agy: exit %d: %s", r.Exit, r.Stdout)
	}
	if row, ok := op1.Ps(t, name); !ok || row.State == "exited" {
		t.Fatalf("detach ended the agy session: %+v", row)
	}
	op1.WaitState(t, name, "idle")
	if r := op1.Op(t, "send", name, "standin recall"); r.Exit != 0 {
		t.Fatalf("send recall: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "wait", name, "--timeout", "15s"); r.Exit != 0 {
		t.Fatalf("wait recall: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	p := op1.Op(t, "peek", name, "-n", "40")
	for _, line := range strings.Split(p.Stdout, "\n") {
		if p.Exit == 0 && strings.Contains(line, "recall:") && strings.Contains(line, token) {
			return
		}
	}
	t.Fatalf("post-detach recall missing %q: exit %d: %s%s", token, p.Exit, p.Stdout, p.Stderr)
}

// evidence: toHeadless holds the Manager lock for up to 5s after an untouched terminal, so other calls stall.
func TestAttachDetachDoesNotStallPs(t *testing.T) {
	op1 := fx.Load(t).Node(0)
	tool, name := fx.Name(t, "pit"), fx.Name(t, "pis")
	if r := op1.Op(t, "tool", "add", "local", tool, "--adapter", "pi", "--path", fx.Load(t).Standin); r.Exit != 0 {
		t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", tool) })
	if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name); r.Exit != 0 {
		t.Fatalf("start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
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
