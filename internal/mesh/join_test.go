package mesh

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

type fakeNet struct {
	peernet.Network
	up        func(context.Context, peernet.JoinSpec) (peernet.Identity, error)
	loggedOut bool
}

func (fakeNet) Log(telemetry.Entry) error { return nil }
func (f *fakeNet) Up(ctx context.Context, s peernet.JoinSpec, _ func(string)) (peernet.Identity, error) {
	return f.up(ctx, s)
}
func (f *fakeNet) Listen(uint16) (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }
func (f *fakeNet) Logout(context.Context) error        { f.loggedOut = true; return nil }
func (f *fakeNet) Close() error                        { return nil }

func TestEphemeralCloseAndKeyedRejoin(t *testing.T) {
	dir, dir2 := t.TempDir(), t.TempDir()
	n1 := &fakeNet{up: func(_ context.Context, s peernet.JoinSpec) (peernet.Identity, error) {
		_ = os.MkdirAll(s.Dir, 0o700)
		return peernet.Identity{Device: s.Hostname}, nil
	}}
	s1 := NewService(dir, func(string, string) (peernet.Network, error) { return n1, nil }, fakeNet{})
	if _, err := s1.join(context.Background(), serve.Request{Params: []byte(`{"name":"w-1","key":"tskey-1","ephemeral":true}`)}, nil); err != nil {
		t.Fatalf("ephemeral join: %v", err)
	}
	if err := s1.Close(context.Background()); err != nil || !n1.loggedOut {
		t.Fatalf("Close err=%v loggedOut=%v", err, n1.loggedOut)
	}
	for _, p := range []string{configPath(dir), TailnetDir(dir)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("Close left %s (err=%v)", p, err)
		}
	}
	stale := filepath.Join(TailnetDir(dir2), "stale")
	if SaveConfig(dir2, Config{Name: "w-1"}) != nil || os.MkdirAll(TailnetDir(dir2), 0o700) != nil || os.WriteFile(stale, []byte("x"), 0o600) != nil {
		t.Fatal("seed stale state failed")
	}
	stuck, gotKey := make(chan struct{}), ""
	s2 := NewService(dir2, func(string, string) (peernet.Network, error) {
		return &fakeNet{up: func(ctx context.Context, s peernet.JoinSpec) (peernet.Identity, error) {
			if s.AuthKey == "" {
				close(stuck)
				<-ctx.Done()
				return peernet.Identity{}, ctx.Err()
			}
			gotKey = s.AuthKey
			return peernet.Identity{Device: s.Hostname}, nil
		}}, nil
	}, fakeNet{})
	s2.Register(serve.New(fakeNet{}, protocol.Caller{Role: protocol.RoleOperator}))
	t.Cleanup(func() { _ = s2.Close(context.Background()) })
	select {
	case <-stuck:
	case <-time.After(10 * time.Second):
		t.Fatal("startup unkeyed attempt never started")
	}
	res, err := s2.join(context.Background(), serve.Request{Params: []byte(`{"name":"w-1","key":"tskey-2","ephemeral":true}`)}, nil)
	if err != nil || !res.(JoinResult).Joined || gotKey != "tskey-2" {
		t.Fatalf("rejoin err=%v res=%+v gotKey=%q", err, res, gotKey)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("keyed rejoin left stale tailnet file (err=%v)", err)
	}
}
