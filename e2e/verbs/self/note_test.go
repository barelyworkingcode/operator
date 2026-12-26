// Package self holds the verb tests of internal/cli/self (note, ask, rename, waiting).
package self

// verb: note
// owns: internal/cli/self/self.go, internal/session/self.go

import (
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type psRow struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Note    string `json:"note"`
	Waiting *struct {
		Until time.Time `json:"until"`
		What  string    `json:"what"`
		Since time.Time `json:"since"`
	} `json:"waiting"`
}

func row(t *testing.T, n *fx.Node, name string) psRow {
	t.Helper()
	var doc struct {
		Sessions []psRow `json:"sessions"`
	}
	n.MustOpJSON(t, &doc, "ps", "local", "--json")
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
	op1.MustAsWorker(t, name, "note", note)
	if got := row(t, op1, name).Note; got != note {
		t.Fatalf("note %q, want %q", got, note)
	}
}
