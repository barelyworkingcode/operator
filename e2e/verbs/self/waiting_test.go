package self

// verb: waiting
// owns: internal/cli/self/self.go, internal/session/notice.go, internal/session/notice_procs.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestWaitingOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	what := fx.Name(t, "ci")
	op1.MustAsWorker(t, name, "waiting", "10m", what)
	if w := row(t, op1, name).Waiting; w == nil || w.What != what {
		t.Fatalf("declared wait not in ps: %+v", w)
	}
	op1.MustAsWorker(t, name, "waiting", "--clear")
	if w := row(t, op1, name).Waiting; w != nil {
		t.Fatalf("wait not cleared: %+v", w)
	}
}
