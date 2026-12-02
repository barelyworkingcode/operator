// Package trace holds the verb tests of internal/cli/trace.
package trace

// verb: trace
// owns: internal/cli/trace/, internal/session/trace.go

import (
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestTraceOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	s := op1.AsWorker(t, name, "send", "chief", "DONE trace-"+name, "--json")
	if s.Exit != 0 {
		t.Fatalf("send: exit %d: %s%s", s.Exit, s.Stdout, s.Stderr)
	}
	var sent struct {
		ID string `json:"message_id"`
	}
	s.JSON(t, &sent)
	var doc struct {
		From struct {
			Session string `json:"session"`
			Role    string `json:"role"`
		} `json:"from"`
		QueuedAt    *time.Time `json:"queued_at"`
		DeliveredAt *time.Time `json:"delivered_at"`
		BusyAt      *time.Time `json:"busy_at"`
		TurnEndAt   *time.Time `json:"turn_end_at"`
	}
	fx.Eventually(t, 15*time.Second, func() bool {
		r := op1.Op(t, "trace", "chief", sent.ID, "--json")
		if r.Exit != 0 {
			return false
		}
		r.JSON(t, &doc)
		return doc.TurnEndAt != nil
	})
	if doc.From.Session != name || doc.From.Role != "worker" || doc.QueuedAt == nil || doc.DeliveredAt == nil || doc.BusyAt == nil {
		t.Fatalf("trace of %s: %+v", sent.ID, doc)
	}
}
