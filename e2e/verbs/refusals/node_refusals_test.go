// Package refusals holds the verb tests of internal/cli/refusals.
package refusals

// verb: node refusals
// owns: internal/cli/refusals/, internal/authz/

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type entry struct {
	Caller  string `json:"caller"`
	Method  string `json:"method"`
	Target  string `json:"target"`
	Outcome string `json:"outcome"`
}

func TestNodeRefusalsOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	worker := op1.Session(t)
	target := fx.Name(t, "none")
	if r := op1.AsWorker(t, worker, "stats", target); r.Exit != 13 {
		t.Fatalf("worker stats: exit %d, want 13: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r := op1.Op(t, "node", "refusals", "--json")
	if r.Exit != 0 {
		t.Fatalf("refusals: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Refusals []entry `json:"refusals"`
	}
	r.JSON(t, &doc)
	found := false
	for _, e := range doc.Refusals {
		if strings.Contains(e.Caller, worker) && e.Method == "stats" && e.Target == target {
			found = e.Outcome == "denied"
			break
		}
	}
	if !found {
		t.Fatalf("no denied stats refusal for %s in %s", worker, r.Stdout)
	}
	txt := op1.Op(t, "node", "refusals")
	if txt.Exit != 0 || !strings.Contains(txt.Stdout, worker) || !strings.Contains(txt.Stdout, "stats "+target) {
		t.Fatalf("refusals text: exit %d: %s%s", txt.Exit, txt.Stdout, txt.Stderr)
	}
}
