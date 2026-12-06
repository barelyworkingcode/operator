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
	var id struct {
		SessionID string `json:"session_id"`
	}
	op1.MustOpJSON(t, &id, "start", "local", "claude", "--dir", t.TempDir(), "--name", name, "--json")
	op1.MustOp(t, "stop", name)
	op1.WaitState(t, name, "exited")
	var res struct {
		SessionID string `json:"session_id"`
	}
	op1.MustOpJSON(t, &res, "resume", name, "--json")
	if id.SessionID == "" || res.SessionID != id.SessionID {
		t.Fatalf("session id %q after resume, was %q", res.SessionID, id.SessionID)
	}
	op1.WaitState(t, name, "idle")

	// Criterion 2.8, the direct path: a session on a configuration that binds no secret resumes.
	tool, cfg := fx.Name(t, "rc"), "plain"
	configured(t, op1, tool, cfg)
	cname := fx.Name(t, "rcs")
	t.Cleanup(func() { op1.Op(t, "kill", cname) })
	op1.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", cname, "--config", cfg)
	op1.WaitState(t, cname, "idle")
	op1.MustOp(t, "stop", cname)
	op1.WaitState(t, cname, "exited")
	op1.MustOp(t, "resume", cname)
	op1.WaitState(t, cname, "idle")
	resumeReadsSecret(t, op1)
	resumeContainerProject(t)
}

func resumeContainerProject(t *testing.T) {
	t.Helper()
	opc := fx.Load(t).StartNode(t, "opcr", fx.NoJoin(), fx.ContainerNode(t))
	secret, proj, name := fx.Name(t, "optest-cr-key"), fx.Name(t, "crproj"), fx.Name(t, "crw")
	value := fx.Name(t, "optest-fake-cr")
	t.Cleanup(func() {
		opc.Op(t, "kill", name)
		opc.Op(t, "project", "rm", proj)
		opc.Op(t, "secret", "rm", secret, "--yes")
	})
	opc.MustOpStdin(t, value+"\n", "secret", "add", secret)
	opc.MustOp(t, "project", "create", proj, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude", "--secret", secret+"=env:OPTEST_CR_KEY")
	opc.MustOp(t, "project", "launch", proj, "--name", name)
	opc.WaitState(t, name, "idle")
	opc.MustOp(t, "stop", name)
	opc.WaitState(t, name, "exited")
	opc.MustOp(t, "project", "rm", proj)
	if r := opc.MustOp(t, "send", name, "standin env-digest OPTEST_CR_KEY"); !strings.HasPrefix(r.Stdout, "resumed ") {
		t.Fatalf("send to a stopped container project session: %s%s", r.Stdout, r.Stderr)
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
		op1.MustOpStdin(t, v+"\n", "secret", "add", secret)
	}
	put(fx.Name(t, "optest-fake-old"))
	op1.MustOp(t, "tool", "config", "add", tool, "bound", "--secret", secret+"=env:OPTEST_RES_KEY")
	name := fx.Name(t, "rcsecs")
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	op1.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name, "--config", "bound")
	op1.WaitState(t, name, "idle")
	op1.MustOp(t, "stop", name)
	op1.WaitState(t, name, "exited")
	fresh := fx.Name(t, "optest-fake-new")
	put(fresh)
	op1.MustOp(t, "resume", name)
	op1.WaitState(t, name, "idle")
	op1.MustOp(t, "send", name, "standin env-digest OPTEST_RES_KEY")
	op1.WaitState(t, name, "idle")
	sum := sha256.Sum256([]byte(fresh))
	if p := op1.MustOp(t, "peek", name, "-n", "20"); !strings.Contains(p.Stdout, "env:OPTEST_RES_KEY:"+hex.EncodeToString(sum[:])) {
		t.Fatalf("the resumed session does not hold the current value: %s", p.Stdout)
	}

	// A send to the stopped session resumes it the same way, with the value bound now.
	op1.MustOp(t, "stop", name)
	op1.WaitState(t, name, "exited")
	latest := fx.Name(t, "optest-fake-latest")
	put(latest)
	if r := op1.MustOp(t, "send", name, "standin env-digest OPTEST_RES_KEY"); !strings.HasPrefix(r.Stdout, "resumed ") {
		t.Fatalf("send to a stopped session: %s%s", r.Stdout, r.Stderr)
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
	n.AddTool(t, "local", tool, "--adapter", "claude", "--path", fx.Load(t).Standin)
	n.MustOp(t, "tool", "config", "add", tool, cfg)
}
