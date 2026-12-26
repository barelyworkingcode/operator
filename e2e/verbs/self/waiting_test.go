package self

// verb: waiting
// owns: internal/cli/self/self.go, internal/session/notice.go, internal/session/notice_procs.go

import (
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestWaitingOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	what := fx.Name(t, "ci")
	op1.MustAsWorker(t, name, "waiting", "10m", what)
	if w := row(t, op1, name).Waiting; w == nil || w.What != what || w.Until.Sub(w.Since).Round(time.Second) != 10*time.Minute {
		t.Fatalf("declared wait not in ps, or not since 10m before its end: %+v", w)
	}
	// A wait whose time has passed stays on the row until it is cleared.
	op1.MustAsWorker(t, name, "waiting", "1s", what)
	fx.Eventually(t, 15*time.Second, func() bool {
		w := row(t, op1, name).Waiting
		return w != nil && time.Now().After(w.Until)
	})
	op1.MustAsWorker(t, name, "waiting", "--clear")
	if w := row(t, op1, name).Waiting; w != nil {
		t.Fatalf("wait not cleared: %+v", w)
	}
}
