package template

// verb: template build
// owns: internal/cli/template/build_service.go, internal/cli/template/template.go, internal/authz/roles.go

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// TestTemplateBuildFails: a worker may not trigger a template build on a peer; it exits 13 and the peer records the refusal.
// evidence: worker refusal on peer template build.
func TestTemplateBuildFails(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	w := op1.Session(t)
	t.Run("worker", func(t *testing.T) {
		r := op1.AsWorker(t, w, "template", "build", "worker")
		if r.Exit != 13 {
			t.Fatalf("exit %d, want 13: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		r = op2.Op(t, "node", "refusals", "--json")
		if r.Exit != 0 {
			t.Fatalf("refusals on %s: exit %d: %s%s", op2.Name, r.Exit, r.Stdout, r.Stderr)
		}
		var doc struct {
			Refusals []struct {
				Caller string `json:"caller"`
				Method string `json:"method"`
			} `json:"refusals"`
		}
		r.JSON(t, &doc)
		for _, e := range doc.Refusals {
			if strings.Contains(e.Caller, w) && e.Method == "config.sync" {
				return
			}
		}
		t.Fatalf("op node refusals on %s lists no config.sync refusal for %s: %s", op2.Name, w, r.Stdout)
	})
}
