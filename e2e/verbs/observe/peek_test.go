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
	name := op1.Session(t, fx.Message("standin journal "+path))
	if r := op1.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	peek := func(args ...string) []string {
		t.Helper()
		r := op1.Op(t, append([]string{"peek", name, "--json"}, args...)...)
		if r.Exit != 0 {
			t.Fatalf("peek %v: exit %d: %s%s", args, r.Exit, r.Stdout, r.Stderr)
		}
		var doc struct {
			Target string   `json:"target"`
			Lines  []string `json:"lines"`
		}
		r.JSON(t, &doc)
		if doc.Target != "local/"+name {
			t.Fatalf("peek %v: target %q", args, doc.Target)
		}
		return doc.Lines
	}
	own := op1.Op(t, "peek", op1.Name+"/"+name, "--json")
	if own.Exit != 0 {
		t.Fatalf("peek %s/%s: exit %d: %s%s", op1.Name, name, own.Exit, own.Stdout, own.Stderr)
	}
	var ownDoc struct {
		Target string   `json:"target"`
		Lines  []string `json:"lines"`
	}
	own.JSON(t, &ownDoc)
	if ownDoc.Target != "local/"+name || len(ownDoc.Lines) == 0 {
		t.Fatalf("peek by the node's own name: target %q, %d lines", ownDoc.Target, len(ownDoc.Lines))
	}
	// A bare name held only on another node is found on the mesh.
	op2 := fx.Load(t).Node(1)
	remote := op2.Session(t)
	found := op1.Op(t, "peek", remote, "--json")
	if found.Exit != 0 {
		t.Fatalf("peek %s held on %s: exit %d: %s%s", remote, op2.Name, found.Exit, found.Stdout, found.Stderr)
	}
	var foundDoc struct {
		Target string `json:"target"`
	}
	found.JSON(t, &foundDoc)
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
	// --follow streams until the session ends: it returns 0 after the stop, with watch's document.
	live := op1.Session(t)
	done := make(chan fx.Result, 1)
	go func() { done <- op1.Op(t, "peek", live, "--follow", "--json") }()
	select {
	case r := <-done:
		t.Fatalf("peek --follow returned before the session stopped: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	case <-time.After(time.Second):
	}
	if r := op1.Op(t, "stop", live); r.Exit != 0 {
		t.Fatalf("stop: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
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
