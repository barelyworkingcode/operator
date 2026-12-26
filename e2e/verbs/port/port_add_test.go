package port

// verb: port add
// owns: internal/cli/port/, internal/portmap/

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type pm struct {
	ID, Name, Created, Expires string
	Src, Dst                   struct {
		Node string
		Port int
	}
	Conns int
	Bytes int64
}

// rig holds the operator node n, the source peer p1 and the target peer p2; x is the source port, y the echo port.
type rig struct {
	t         *testing.T
	n, p1, p2 *fx.Node
	x, y      int
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// newRig serves one connection: it reads "ping", answers "pong", then closes once the client half-closes.
func newRig(t *testing.T, name string) *rig {
	f := fx.Load(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, n: f.StartNode(t, name, fx.ChiefTag()), p1: f.Node(1), p2: f.Node(2), x: freePort(t), y: l.Addr().(*net.TCPAddr).Port}
	t.Cleanup(func() { l.Close() })
	go func() {
		if c, err := l.Accept(); err == nil {
			defer c.Close()
			if _, err := io.ReadFull(c, make([]byte, 4)); err == nil {
				c.Write([]byte("pong"))
				io.Copy(io.Discard, c)
			}
		}
	}()
	return r
}

func (r *rig) src() string { return fmt.Sprintf("%s:%d", r.p1.Name, r.x) }

func (r *rig) add(extra ...string) (m pm) {
	args := append([]string{"port", "add", r.src(), fmt.Sprintf("%s:%d", r.p2.Name, r.y), "--json"}, extra...)
	r.n.MustOpJSON(r.t, &m, args...)
	return m
}

func (r *rig) find(id string, args ...string) (m pm) {
	var out struct{ Maps []pm }
	r.n.MustOpJSON(r.t, &out, append(append([]string{"port", "ls"}, args...), "--json")...)
	for _, got := range out.Maps {
		if got.ID == id {
			m = got
		}
	}
	return m
}

// logged waits until both peers' node logs hold the audit op for the map.
func (r *rig) logged(op, id string) {
	fx.Eventually(r.t, 15*time.Second, func() bool {
		for _, p := range []*fx.Node{r.p1, r.p2} {
			b, _ := os.ReadFile(filepath.Join(p.Home, ".op", "log", "op.jsonl"))
			if !strings.Contains(string(b), `"op":"`+op+`"`) || !strings.Contains(string(b), id) {
				return false
			}
		}
		return true
	})
}

func (r *rig) dial() *net.TCPConn {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", r.x), 5*time.Second)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(20 * time.Second))
	return c.(*net.TCPConn)
}

func TestPortAddOK(t *testing.T) {
	t.Parallel()
	r := newRig(t, "port-add")
	m := r.add()
	if !regexp.MustCompile(`^[0-9a-f]{8}$`).MatchString(m.ID) || m.Src.Port != r.x || m.Dst.Port != r.y ||
		m.Src.Node != r.p1.Name || m.Dst.Node != r.p2.Name || m.Name != "" || m.Created == "" || m.Expires != "" {
		t.Fatalf("port add json: %+v", m)
	}
	c := r.dial()
	c.Write([]byte("ping"))
	c.CloseWrite()
	if b, err := io.ReadAll(c); err != nil || string(b) != "pong" {
		t.Fatalf("half-close exchange: read %q, %v, want pong then EOF", b, err)
	}
	r.logged("portmap.add", m.ID)

	r.x = freePort(t)
	m2 := r.add("--ttl", "1s", "--name", "npm")
	if m2.Name != "npm" || m2.Expires == "" {
		t.Fatalf("ttl map json: %+v", m2)
	}
	fx.Eventually(t, 20*time.Second, func() bool { return r.find(m2.ID).ID == "" })
	r.logged("portmap.expire", m2.ID)

	if w := r.n.AsWorker(t, r.n.Session(t), "port", "add", r.src(), r.p2.Name+":1"); w.Exit != 13 {
		t.Fatalf("worker port add: exit %d, want 13: %s%s", w.Exit, w.Stdout, w.Stderr)
	}
}
