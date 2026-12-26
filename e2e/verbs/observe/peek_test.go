package observe

// verb: peek
// owns: internal/cli/observe/session.go, internal/session/peek.go, internal/session/transcript.go, internal/session/watch.go, internal/session/follow.go

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestPeekOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	asst := func(block string) string {
		return `{"type":"assistant","message":{"role":"assistant","content":[` + block + `]}}`
	}
	journal := strings.Join([]string{
		asst(`{"type":"text","text":"before the call"}`),
		asst(`{"type":"tool_use","id":"tu-1","name":"Bash","input":{"command":"ls"}}`),
		asst(`{"type":"text","text":"after the call"}`),
	}, "\n") + "\n"
	path := filepath.Join(t.TempDir(), "journal")
	if err := os.WriteFile(path, []byte(journal), 0o644); err != nil {
		t.Fatal(err)
	}
	name := op1.Session(t, fx.Message("see [notes.md](file:///tmp/notes.md)\nstandin journal "+path))
	op1.MustOp(t, "wait", name, "--timeout", "30s")
	// A Markdown link in the preview shows as its label.
	if got := op1.MustPsRow(t, name, "local").LastLine; got != "echo: see notes.md" {
		t.Fatalf("ps last_line: %q", got)
	}
	peek := func(args ...string) []string {
		t.Helper()
		var doc struct {
			Target string   `json:"target"`
			Lines  []string `json:"lines"`
		}
		op1.MustOpJSON(t, &doc, append([]string{"peek", name, "--json"}, args...)...)
		if doc.Target != "local/"+name {
			t.Fatalf("peek %v: target %q", args, doc.Target)
		}
		return doc.Lines
	}
	var ownDoc struct {
		Target string   `json:"target"`
		Lines  []string `json:"lines"`
	}
	op1.MustOpJSON(t, &ownDoc, "peek", op1.Name+"/"+name, "--json")
	if ownDoc.Target != "local/"+name || len(ownDoc.Lines) == 0 {
		t.Fatalf("peek by the node's own name: target %q, %d lines", ownDoc.Target, len(ownDoc.Lines))
	}
	// A bare name held only on another node is found on the mesh.
	op2 := fx.Load(t).Node(1)
	remote := op2.Session(t)
	var foundDoc struct {
		Target string `json:"target"`
	}
	op1.MustOpJSON(t, &foundDoc, "peek", remote, "--json")
	if foundDoc.Target != op2.Name+"/"+remote {
		t.Fatalf("peek of a remote bare name: target %q, want %s/%s", foundDoc.Target, op2.Name, remote)
	}
	has := func(lines []string, sub string) bool {
		for _, l := range lines {
			if strings.Contains(l, sub) {
				return true
			}
		}
		return false
	}
	plain := peek("-n", "5")
	if len(plain) == 0 || len(plain) > 5 || !has(plain, "Bash") {
		t.Fatalf("peek -n 5: %q", plain)
	}
	kept := peek("-n", "5", "--no-tools")
	if len(kept) == 0 || len(kept) > 5 || has(kept, "Bash") || !has(kept, "before the call") || !has(kept, "after the call") {
		t.Fatalf("peek -n 5 --no-tools: %q", kept)
	}
	two := peek("-n", "2", "--no-tools")
	if len(two) != 2 || has(two, "Bash") {
		t.Fatalf("peek -n 2 --no-tools: %q", two)
	}
	// `chief` names the root chief whatever it is called; a worker is refused and a session literally named chief wins.
	n := fx.Load(t).StartNode(t, "opchief", fx.NoJoin())
	c := fx.Name(t, "ch")
	n.MustOp(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", c, "--role", "chief")
	t.Cleanup(func() { n.Op(t, "kill", c) })
	n.MustOp(t, "send", c, "hello chief")
	n.MustOp(t, "wait", c, "--timeout", "30s")
	var chiefDoc struct {
		Target string   `json:"target"`
		Lines  []string `json:"lines"`
	}
	n.MustOpJSON(t, &chiefDoc, "peek", "chief", "--json")
	if chiefDoc.Target != "local/"+c || len(chiefDoc.Lines) == 0 {
		t.Fatalf("peek chief: target %q, %d lines, want local/%s", chiefDoc.Target, len(chiefDoc.Lines), c)
	}
	var statsDoc struct {
		Name string `json:"name"`
	}
	n.MustOpJSON(t, &statsDoc, "stats", "chief", "--json")
	if statsDoc.Name != c {
		t.Fatalf("stats chief: name %q, want %s", statsDoc.Name, c)
	}
	w := n.Session(t)
	if r := n.AsWorker(t, w, "peek", "chief"); r.Exit != 13 {
		t.Fatalf("worker peek chief: exit %d, want 13: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	n.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(n.Home, "chief"))
	var topic struct {
		ID   string `json:"id"`
		Lead string `json:"lead"`
	}
	n.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "pkt"), "--json")
	t.Cleanup(func() { n.Op(t, "topic", "done", topic.ID) })
	if r := n.AsWorker(t, topic.Lead, "stop", "chief"); r.Exit != 13 {
		t.Fatalf("lead stop chief: exit %d, want 13: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	n2 := fx.Load(t).StartNode(t, "opchief2", fx.NoJoin())
	n2.MustOp(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", "chief", "--role", "chief")
	n2.WaitState(t, "chief", "idle")
	n2.MustOp(t, "stop", "chief")
	n2.WaitState(t, "chief", "exited")
	other := fx.Name(t, "ch")
	n2.MustOp(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", other, "--role", "chief")
	t.Cleanup(func() { n2.Op(t, "kill", other); n2.Op(t, "kill", "chief") })
	n2.MustOpJSON(t, &chiefDoc, "peek", "chief", "--json")
	if chiefDoc.Target != "local/chief" {
		t.Fatalf("peek chief beside a session named chief: target %q", chiefDoc.Target)
	}

	// --follow streams until the session ends: it returns 0 after the stop, with watch's document.
	live := op1.Session(t)
	done := make(chan fx.Result, 1)
	go func() { done <- op1.Op(t, "peek", live, "--follow", "--json") }()
	select {
	case r := <-done:
		t.Fatalf("peek --follow returned before the session stopped: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	case <-time.After(time.Second):
	}
	op1.MustOp(t, "stop", live)
	select {
	case r := <-done:
		if r.Exit != 0 {
			t.Fatalf("peek --follow: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var fd struct {
			Target string `json:"target"`
			State  string `json:"state"`
		}
		r.JSON(t, &fd)
		if fd.Target != "local/"+live || fd.State != "exited" {
			t.Fatalf("peek --follow document: %s", r.Stdout)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("peek --follow did not return after the session stopped")
	}
}
