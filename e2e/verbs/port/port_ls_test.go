package port

// verb: port ls
// owns: internal/cli/port/, internal/portmap/

import (
	"io"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestPortLsOK(t *testing.T) {
	t.Parallel()
	r := newRig(t, "port-ls")
	m := r.add()
	c := r.dial()
	c.Write([]byte("ping"))
	if _, err := io.ReadFull(c, make([]byte, 4)); err != nil {
		t.Fatal(err)
	}
	fx.Eventually(t, 15*time.Second, func() bool {
		got := r.find(m.ID)
		return got.Conns == 1 && got.Bytes > 0
	})
	if r.find(m.ID, r.p2.Name).ID == "" {
		t.Fatalf("port ls %s does not list %s", r.p2.Name, m.ID)
	}
}
