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
	op1.MustOp(t, "wait", name, "--timeout", "30s")
	var doc struct {
		Turns []struct {
			Turn  int `json:"turn"`
			Usage struct {
				In  int `json:"input_tokens"`
				Out int `json:"output_tokens"`
			} `json:"usage"`
		} `json:"turns"`
	}
	r := op1.MustOpJSON(t, &doc, "stats", name, "--json")
	if len(doc.Turns) != 1 || doc.Turns[0].Usage.In != 11 || doc.Turns[0].Usage.Out != 22 {
		t.Fatalf("stats: %s", r.Stdout)
	}
}
