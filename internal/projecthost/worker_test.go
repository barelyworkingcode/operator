package projecthost

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

// The cache mounts as the engine keeps it: volume names as volumes, host folders as binds, none as nothing.
func TestWorkerSpecStorage(t *testing.T) {
	for _, tc := range []struct {
		name, cache string
		volume      bool
		mounts      int
	}{
		{"volume", "op-cache-p", true, 2},
		{"folder", "/state/cache/p", false, 2},
		{"none", "", false, 1},
	} {
		row, spec := WorkerSpec(WorkerOptions{Key: "p", Host: "p-1", Mirror: "/state/mirrors/p.git", Cache: tc.cache, Home: "/home/dev"})
		if len(spec.Mounts) != tc.mounts {
			t.Fatalf("%s: %d mounts, want %d: %+v", tc.name, len(spec.Mounts), tc.mounts, spec.Mounts)
		}
		for _, m := range spec.Mounts[1:] {
			if m.Volume != tc.volume {
				t.Errorf("%s: mount %s volume %t, want %t", tc.name, m.Source, m.Volume, tc.volume)
			}
		}
		if recorded := len(row.Container.Mounts) == 2; recorded != (tc.name == "folder") {
			t.Errorf("%s: row mounts %+v", tc.name, row.Container.Mounts)
		}
	}
	_, spec := WorkerSpec(WorkerOptions{Key: "p", Host: "p-1", Topic: "t-1", Node: "op9", NodeID: "id9", Home: "/home/dev"})
	if spec.PidsLimit != 2048 || !spec.CapDropAll || !spec.NoNewPrivs {
		t.Errorf("hardening: PidsLimit %d CapDropAll %t NoNewPrivs %t, want 2048 true true", spec.PidsLimit, spec.CapDropAll, spec.NoNewPrivs)
	}
	for k, v := range map[string]string{container.ProjectLabel: "p", container.TopicLabel: "t-1", container.NodeLabel: "op9", container.NodeIDLabel: "id9"} {
		if spec.Labels[k] != v {
			t.Errorf("label %s = %q, want %q: %v", k, spec.Labels[k], v, spec.Labels)
		}
	}
}

// guestRuntime is an engine whose one container's node answers over Open with the given handlers.
type guestRuntime struct {
	container.Runtime
	info     container.Container
	handlers map[string]serve.Handler
	streams  map[string]serve.StreamHandler
	stopped  []string
}

func (g *guestRuntime) Inspect(context.Context, string) (container.Container, error) {
	return g.info, nil
}
func (g *guestRuntime) Start(context.Context, string) error { return nil }
func (g *guestRuntime) Stop(_ context.Context, name string) error {
	g.stopped = append(g.stopped, name)
	return nil
}

func (g *guestRuntime) Open(ctx context.Context, _ string, _ container.OpenSpec) (container.Channel, error) {
	srv := serve.New(telemetry.NewJSONL(os.DevNull), protocol.Caller{Carrier: "pipe", Role: protocol.RoleOperator})
	for m, h := range g.handlers {
		srv.Handle(m, h)
	}
	for m, h := range g.streams {
		srv.HandleStream(m, h)
	}
	host, guest := net.Pipe()
	go func() { _ = srv.Serve(ctx, guest, guest); guest.Close() }()
	return pipeChannel{host}, nil
}

type pipeChannel struct{ net.Conn }

func (pipeChannel) Exit() (int, string, error) { return 0, "", nil }

// A worker with no session, a clean /work and its branch merged in the project folder is safe to remove.
func TestWorkSafeOK(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q", "-b", "main")
	runGit("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x")
	head := runGit("rev-parse", "HEAD")
	runGit("remote", "add", "origin", "https://invalid.example/private.git")
	var asked string
	var archErr error
	status := node.WorkerStatus{Branches: head + " main", Head: head, Checked: true}
	rt := &guestRuntime{
		info: container.Container{Image: "op-worker:abc", State: "running", Labels: map[string]string{container.ProjectLabel: "p"}},
		handlers: map[string]serve.Handler{
			"ps": func(context.Context, serve.Request) (any, error) { return map[string]any{"sessions": []any{}}, nil },
			"worker.status": func(_ context.Context, req serve.Request) (any, error) {
				asked = string(req.Params)
				return status, nil
			},
		},
		streams: map[string]serve.StreamHandler{
			"worker.archive": func(_ context.Context, _ serve.Request, st *serve.Stream) (any, error) {
				if archErr != nil {
					return nil, archErr
				}
				_ = st.Event(node.WorkerArchiveChunk{Data: []byte("tar-bytes")})
				return node.WorkerArchiveResult{Bytes: 9, Git: true}, nil
			},
		},
	}
	h := hosts.Host{Name: "p-1", Kind: hosts.KindContainer, Container: &hosts.Container{
		Project: "p", Template: "worker", Dir: dir, Worker: true, NodeMain: true, Runtime: "driver:docker",
	}}
	if err := WorkSafe(context.Background(), rt, h); err != nil || !strings.Contains(asked, `"git"`) {
		t.Fatalf("WorkSafe: err=%v asked=%s", err, asked)
	}
	var ue *UnsafeError
	rt.info.State, status.Changed = "stopped", " M a.txt"
	if err := WorkSafe(context.Background(), rt, h); !errors.As(err, &ue) || ue.Running || !slices.Contains(rt.stopped, "p-1") {
		t.Fatalf("WorkSafe stopped dirty: err=%v stopped=%v", err, rt.stopped)
	}
	rt.stopped = nil
	saved, reason, err := CheckOrArchiveWork(context.Background(), rt, h, filepath.Join(t.TempDir(), "kept-work"))
	if b, rerr := os.ReadFile(saved); err != nil || saved == "" || reason == "" || rerr != nil || string(b) != "tar-bytes" || !slices.Contains(rt.stopped, "p-1") {
		t.Fatalf("CheckOrArchiveWork: saved=%q reason=%q err=%v rerr=%v stopped=%v", saved, reason, err, rerr, rt.stopped)
	}
	rt.info.State, rt.stopped, archErr = "running", nil, errors.New("unknown_method")
	if _, _, err := CheckOrArchiveWork(context.Background(), rt, h, filepath.Join(t.TempDir(), "kept-work")); err == nil || !slices.Contains(rt.stopped, "p-1") {
		t.Fatalf("CheckOrArchiveWork archive failure on running VM: err=%v stopped=%v", err, rt.stopped)
	}
}
