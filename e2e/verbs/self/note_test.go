// Package self holds the verb tests of internal/cli/self (note, ask, rename, waiting).
package self

// verb: note
// owns: internal/cli/self/self.go, internal/session/self.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type psRow struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Note    string `json:"note"`
	Waiting *struct {
		What string `json:"what"`
	} `json:"waiting"`
}

func row(t *testing.T, n *fx.Node, name string) psRow {
	t.Helper()
	r := n.Op(t, "ps", "local", "--json")
	if r.Exit != 0 {
		t.Fatalf("ps: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Sessions []psRow `json:"sessions"`
	}
	r.JSON(t, &doc)
	for _, s := range doc.Sessions {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("session %s is not in op ps", name)
	return psRow{}
}

func TestNoteOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	note := fx.Name(t, "note")
	if r := op1.AsWorker(t, name, "note", note); r.Exit != 0 {
		t.Fatalf("note: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := row(t, op1, name).Note; got != note {
		t.Fatalf("note %q, want %q", got, note)
	}
}
