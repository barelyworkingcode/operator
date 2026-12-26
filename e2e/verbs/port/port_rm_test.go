package port

// verb: port rm
// owns: internal/cli/port/, internal/portmap/

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestPortRmOK(t *testing.T) {
	t.Parallel()
	r := newRig(t, "port-rm")
	m := r.add()
	if out := r.n.MustOp(t, "port", "rm", r.src()).Stdout; !strings.Contains(out, "removed port "+m.ID) {
		t.Fatalf("port rm: %q", out)
	}
	if r.find(m.ID).ID != "" {
		t.Fatalf("map %s still listed after rm", m.ID)
	}
	if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", r.x), 2*time.Second); err == nil {
		c.Close()
		t.Fatalf("127.0.0.1:%d still accepts after rm", r.x)
	}
	r.logged("portmap.rm", m.ID)
}
