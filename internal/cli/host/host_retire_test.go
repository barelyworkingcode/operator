package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/transport"
)

type pipeConn struct {
	transport.Transport
	net.Conn
}

func (pipeConn) Exit() (int, string, error)                         { return 0, "", nil }
func (pipeConn) Kind() string                                       { return "pipe" }
func (p pipeConn) Dial(context.Context) (io.ReadWriteCloser, error) { return p.Conn, nil }

// vmRetireEngine models an IsolationVM runtime with a running worker that supports worker.archive and node.down.
type vmRetireEngine struct {
	container.Runtime
	order           []string
	sessions        []any
	clean, archived bool
}

func (*vmRetireEngine) Check(context.Context) error { return nil }
func (*vmRetireEngine) Capabilities() container.Capabilities {
	return container.Capabilities{Isolation: container.IsolationVM}
}
func (*vmRetireEngine) Stop(context.Context, string) error { return nil }
func (e *vmRetireEngine) Destroy(context.Context, string) error {
	e.order = append(e.order, "destroy")
	return nil
}
func (*vmRetireEngine) Inspect(context.Context, string) (container.Container, error) {
	return container.Container{Image: "op-worker:abc", State: "running", Labels: map[string]string{container.ProjectLabel: "p", container.TopicLabel: "t-vm", container.NodeIDLabel: "n"}}, nil
}
func (e *vmRetireEngine) Open(ctx context.Context, _ string, _ container.OpenSpec) (container.Channel, error) {
	srv := serve.New(telemetry.NewJSONL(os.DevNull), protocol.Caller{Carrier: "pipe", Role: protocol.RoleOperator})
	srv.Handle("ps", func(context.Context, serve.Request) (any, error) { return map[string]any{"sessions": e.sessions}, nil })
	srv.Handle("worker.status", func(context.Context, serve.Request) (any, error) {
		if e.clean {
			return node.WorkerStatus{Checked: true}, nil
		}
		return node.WorkerStatus{Changed: " M a.txt"}, nil
	})
	srv.Handle("node.down", func(context.Context, serve.Request) (any, error) {
		e.order = append(e.order, "node.down")
		return map[string]any{"ok": true}, nil
	})
	srv.HandleStream("worker.archive", func(_ context.Context, _ serve.Request, st *serve.Stream) (any, error) {
		e.archived = true
		_ = st.Event(node.WorkerArchiveChunk{Data: []byte("vm-archive")})
		return node.WorkerArchiveResult{Bytes: 10, Git: true}, nil
	})
	hc, gc := net.Pipe()
	go func() { _ = srv.Serve(ctx, gc, gc); gc.Close() }()
	return pipeConn{Conn: hc}, nil
}

// reapEngine lists one exited rowless container of the topic, or, when down, fails Check and every listing.
type reapEngine struct {
	container.Runtime
	name, nodeID string
	down         bool
}

func (e reapEngine) Check(context.Context) error {
	if e.down {
		return container.ErrUnavailable
	}
	return nil
}
func (e reapEngine) Capabilities() container.Capabilities  { return container.Capabilities{} }
func (e reapEngine) Destroy(context.Context, string) error { return nil }
func (e reapEngine) Containers(context.Context, string) ([]container.Held, error) {
	if e.down {
		return nil, errors.New("podman container ls: cannot clone: Operation not permitted")
	}
	return []container.Held{{Name: e.name + "-1", State: "exited",
		Labels: map[string]string{container.TopicLabel: "t1", container.NodeIDLabel: e.nodeID}}}, nil
}
func (reapEngine) Volumes(context.Context) ([]container.HeldVolume, error) { return nil, nil }
func (reapEngine) Images(context.Context) ([]container.HeldImage, error)   { return nil, nil }
func (reapEngine) RemoveImageID(context.Context, string) error             { return nil }

// An engine that does not answer is passed over, and the engines after it are still reaped.
func TestReapRowlessSkipsUnavailableEngine(t *testing.T) {
	t.Setenv("OP_CONTAINER", "")
	state := t.TempDir()
	id, err := authz.NodeID(state)
	if err != nil {
		t.Fatal(err)
	}
	first := "driver:cloudhv"
	if err := hosts.Save(state, hosts.File{Hosts: []hosts.Host{{Name: hosts.Local, Kind: hosts.KindLocal,
		Isolation: &hosts.Isolation{Minimum: "container", Offers: map[string]string{"container": "driver:docker", "vm": first}}}}}); err != nil {
		t.Fatal(err)
	}
	deps := base.Deps{StateDir: state, Runtimes: func(name string) (container.Runtime, error) {
		return reapEngine{name: name, nodeID: id, down: name == first}, nil
	}}
	var sweep WorkerSweep
	if err := reapRowlessContainers(context.Background(), deps, hosts.File{}, "t1", true, &sweep); err != nil {
		t.Fatalf("reap: %v", err)
	}
	if len(sweep.Removed) == 0 {
		t.Fatalf("no container reaped past the unavailable engine %s: %+v", first, sweep)
	}
	for _, r := range sweep.Removed {
		if r.Host == first+"-1" {
			t.Errorf("reaped %s of the unavailable engine", r.Host)
		}
	}
	if err := hosts.Save(state, hosts.File{Hosts: []hosts.Host{{
		Name: "p-1", Kind: hosts.KindContainer,
		Container: &hosts.Container{Project: "p", Template: "worker", Image: "op-worker:abc", Lifetime: "ephemeral", Worker: true, NodeMain: true, Runtime: "driver:cloudhv"},
	}}}); err != nil {
		t.Fatal(err)
	}
	ctx, vmRT := context.Background(), &vmRetireEngine{}
	out, err := NewRetireService(base.Deps{
		StateDir: state, Logger: telemetry.NewJSONL(os.DevNull),
		Runtimes: func(string) (container.Runtime, error) { return vmRT, nil },
		Transports: func(hosts.Host) (transport.Transport, error) {
			ch, err := vmRT.Open(ctx, "p-1", container.OpenSpec{})
			return ch.(pipeConn), err
		},
	}, telemetry.NewJSONL(os.DevNull)).handle(ctx, serve.Request{
		Caller: protocol.Caller{Role: protocol.RoleOperator}, Params: json.RawMessage(`{"host":"p-1"}`),
	})
	if err != nil {
		t.Fatalf("worker.retire: %v", err)
	}
	res := out.(RetireResult)
	if b, rerr := os.ReadFile(res.SavedWork); !res.Removed || !strings.HasPrefix(res.SavedWork, filepath.Join(state, "kept-work")) || !slices.Equal(vmRT.order, []string{"node.down", "destroy"}) || rerr != nil || string(b) != "vm-archive" {
		t.Fatalf("worker.retire: res=%+v order=%v rerr=%v", res, vmRT.order, rerr)
	}
	hf, err := hosts.Load(state)
	if _, ok := hf.Find("p-1"); err != nil || ok {
		t.Fatalf("hosts.json after retire: err=%v stillHas=%v", err, ok)
	}
	vmDeps := func(dir string, rt *vmRetireEngine) base.Deps {
		return base.Deps{StateDir: dir, Logger: telemetry.NewJSONL(os.DevNull),
			Runtimes: func(string) (container.Runtime, error) { return rt, nil },
			Transports: func(hosts.Host) (transport.Transport, error) {
				ch, err := rt.Open(ctx, "", container.OpenSpec{})
				return ch.(pipeConn), err
			}}
	}
	seedVM := func(dir, name string) {
		if err := hosts.Save(dir, hosts.File{Hosts: []hosts.Host{{Name: name, Kind: hosts.KindContainer, Container: &hosts.Container{
			Project: "p", Template: "worker", Image: "op-worker:abc", Lifetime: "persistent", Worker: true, Topic: "t-vm", NodeMain: true, Runtime: "driver:cloudhv",
		}}}}); err != nil {
			t.Fatal(err)
		}
	}
	live, vmState := []any{map[string]any{"name": "w1", "state": "idle"}}, t.TempDir()
	seedVM(vmState, "vm-dirty")
	dirtyRT := &vmRetireEngine{sessions: live}
	if sw, err := ReapTopicWorkers(ctx, vmDeps(vmState, dirtyRT), "t-vm", false); err != nil || len(sw.Kept) != 1 || sw.Kept[0].Host != "vm-dirty" || sw.Kept[0].Reason == "" || len(dirtyRT.order) != 0 || dirtyRT.archived {
		t.Fatalf("dirty VM reap: err=%v sw=%+v order=%v archived=%v", err, sw, dirtyRT.order, dirtyRT.archived)
	}
	if _, err := os.Stat(filepath.Join(vmState, "kept-work")); !os.IsNotExist(err) {
		t.Fatalf("dirty VM reap created kept-work: err=%v", err)
	}
	seedVM(vmState, "vm-clean")
	cleanRT := &vmRetireEngine{sessions: live, clean: true}
	if sw, err := ReapTopicWorkers(ctx, vmDeps(vmState, cleanRT), "t-vm", false); err != nil || len(sw.Kept) != 0 || len(sw.Removed) != 1 || !slices.Equal(cleanRT.order, []string{"node.down", "destroy"}) || cleanRT.archived {
		t.Fatalf("clean VM reap: err=%v sw=%+v order=%v archived=%v", err, sw, cleanRT.order, cleanRT.archived)
	}
	if hf, err := hosts.Load(vmState); err != nil {
		t.Fatal(err)
	} else if _, ok := hf.Find("vm-clean"); ok {
		t.Fatalf("hosts.json still has vm-clean after VM reap")
	}
}
