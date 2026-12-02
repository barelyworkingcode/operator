// Package resume holds the verb tests of internal/cli/resume.
package resume

// verb: resume
// owns: internal/cli/resume/resume.go, internal/session/resume.go, internal/session/recover.go, internal/session/cold.go

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestResumeOK(t *testing.T) {
	// Serial: it writes a tool to the node's store, one file per node.
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "r")
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	start := op1.Op(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", name, "--json")
	if start.Exit != 0 {
		t.Fatalf("start: exit %d: %s%s", start.Exit, start.Stdout, start.Stderr)
	}
	var id struct {
		SessionID string `json:"session_id"`
	}
	start.JSON(t, &id)
	if r := op1.Op(t, "stop", name); r.Exit != 0 {
		t.Fatalf("stop: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op1.WaitState(t, name, "exited")
	r := op1.Op(t, "resume", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("resume: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var res struct {
		SessionID string `json:"session_id"`
	}
	r.JSON(t, &res)
	if id.SessionID == "" || res.SessionID != id.SessionID {
		t.Fatalf("session id %q after resume, was %q", res.SessionID, id.SessionID)
	}
	op1.WaitState(t, name, "idle")

	// Criterion 2.8, the direct path: a session on a configuration that binds no secret resumes.
	tool, cfg := fx.Name(t, "rc"), "plain"
	configured(t, op1, tool, cfg)
	cname := fx.Name(t, "rcs")
	t.Cleanup(func() { op1.Op(t, "kill", cname) })
	if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", cname, "--config", cfg); r.Exit != 0 {
		t.Fatalf("start --config: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op1.WaitState(t, cname, "idle")
	if r := op1.Op(t, "stop", cname); r.Exit != 0 {
		t.Fatalf("stop: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op1.WaitState(t, cname, "exited")
	if r := op1.Op(t, "resume", cname); r.Exit != 0 {
		t.Fatalf("resume of a configured session: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op1.WaitState(t, cname, "idle")
	resumeReadsSecret(t, op1)
	resumeContainerProject(t)
}

func resumeContainerProject(t *testing.T) {
	t.Helper()
	opc := fx.Load(t).StartNode(t, "opcr", fx.NoJoin(), fx.ContainerNode(t))
	ok := func(what string, r fx.Result) {
		t.Helper()
		if r.Exit != 0 {
			t.Fatalf("%s: exit %d: %s%s", what, r.Exit, r.Stdout, r.Stderr)
		}
	}
	secret, proj, name := fx.Name(t, "optest-cr-key"), fx.Name(t, "crproj"), fx.Name(t, "crw")
	value := fx.Name(t, "optest-fake-cr")
	t.Cleanup(func() {
		opc.Op(t, "kill", name)
		opc.Op(t, "project", "rm", proj)
		opc.Op(t, "secret", "rm", secret, "--yes")
	})
	ok("secret add", opc.OpStdin(t, value+"\n", "secret", "add", secret))
	ok("project create", opc.Op(t, "project", "create", proj, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude", "--secret", secret+"=env:OPTEST_CR_KEY"))
	ok("project launch", opc.Op(t, "project", "launch", proj, "--name", name))
	opc.WaitState(t, name, "idle")
	ok("stop", opc.Op(t, "stop", name))
	opc.WaitState(t, name, "exited")
	ok("project rm", opc.Op(t, "project", "rm", proj))
	r := opc.Op(t, "send", name, "standin env-digest OPTEST_CR_KEY")
	if r.Exit != 0 || !strings.HasPrefix(r.Stdout, "resumed ") {
		t.Fatalf("send to a stopped container project session: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	sum := sha256.Sum256([]byte(value))
	fx.Eventually(t, 30*time.Second, func() bool {
		p := opc.Op(t, "peek", name, "-n", "40")
		return p.Exit == 0 && strings.Contains(p.Stdout, "env:OPTEST_CR_KEY:"+hex.EncodeToString(sum[:]))
	})
}

func resumeReadsSecret(t *testing.T, op1 *fx.Node) {
	t.Helper()
	tool, secret := fx.Name(t, "rcsec"), fx.Name(t, "optest-res-key")
	configured(t, op1, tool, "bound")
	t.Cleanup(func() { op1.Op(t, "secret", "rm", secret, "--yes") })
	put := func(v string) {
		op1.Op(t, "secret", "rm", secret, "--yes")
		if r := op1.OpStdin(t, v+"\n", "secret", "add", secret); r.Exit != 0 {
			t.Fatalf("secret add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	}
	put(fx.Name(t, "optest-fake-old"))
	if r := op1.Op(t, "tool", "config", "add", tool, "bound", "--secret", secret+"=env:OPTEST_RES_KEY"); r.Exit != 0 {
		t.Fatalf("config add --secret: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	name := fx.Name(t, "rcsecs")
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name, "--config", "bound"); r.Exit != 0 {
		t.Fatalf("start --config: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op1.WaitState(t, name, "idle")
	if r := op1.Op(t, "stop", name); r.Exit != 0 {
		t.Fatalf("stop: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op1.WaitState(t, name, "exited")
	fresh := fx.Name(t, "optest-fake-new")
	put(fresh)
	if r := op1.Op(t, "resume", name); r.Exit != 0 {
		t.Fatalf("resume: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op1.WaitState(t, name, "idle")
	if r := op1.Op(t, "send", name, "standin env-digest OPTEST_RES_KEY"); r.Exit != 0 {
		t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op1.WaitState(t, name, "idle")
	sum := sha256.Sum256([]byte(fresh))
	if p := op1.Op(t, "peek", name, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, "env:OPTEST_RES_KEY:"+hex.EncodeToString(sum[:])) {
		t.Fatalf("the resumed session does not hold the current value: exit %d: %s", p.Exit, p.Stdout)
	}

	// A send to the stopped session resumes it the same way, with the value bound now.
	if r := op1.Op(t, "stop", name); r.Exit != 0 {
		t.Fatalf("stop: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op1.WaitState(t, name, "exited")
	latest := fx.Name(t, "optest-fake-latest")
	put(latest)
	if r := op1.Op(t, "send", name, "standin env-digest OPTEST_RES_KEY"); r.Exit != 0 || !strings.HasPrefix(r.Stdout, "resumed ") {
		t.Fatalf("send to a stopped session: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	sum = sha256.Sum256([]byte(latest))
	fx.Eventually(t, 30*time.Second, func() bool {
		p := op1.Op(t, "peek", name, "-n", "40")
		return p.Exit == 0 && strings.Contains(p.Stdout, "env:OPTEST_RES_KEY:"+hex.EncodeToString(sum[:]))
	})
}

// configured records a tool with one configuration on the node and removes the tool when the test ends.
func configured(t *testing.T, n *fx.Node, tool, cfg string) {
	t.Helper()
	if r := n.Op(t, "tool", "add", "local", tool, "--adapter", "claude", "--path", fx.Load(t).Standin); r.Exit != 0 {
		t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "tool", "rm", "local", tool) })
	if r := n.Op(t, "tool", "config", "add", tool, cfg); r.Exit != 0 {
		t.Fatalf("config add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}
