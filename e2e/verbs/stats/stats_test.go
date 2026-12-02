// Package stats holds the verb tests of internal/cli/stats.
package stats

// verb: stats
// owns: internal/cli/stats/, internal/session/stats.go, internal/session/counters.go, internal/session/cache.go, internal/usage/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestStatsOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t, fx.Message("standin usage 11 22 33 44"))
	if r := op1.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r := op1.Op(t, "stats", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("stats: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Turns []struct {
			Turn  int `json:"turn"`
			Usage struct {
				In  int `json:"input_tokens"`
				Out int `json:"output_tokens"`
			} `json:"usage"`
		} `json:"turns"`
	}
	r.JSON(t, &doc)
	if len(doc.Turns) != 1 || doc.Turns[0].Usage.In != 11 || doc.Turns[0].Usage.Out != 22 {
		t.Fatalf("stats: %s", r.Stdout)
	}
}
