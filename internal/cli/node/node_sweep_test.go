package node

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/sweep"
	"barelyworkingcode/operator/internal/telemetry"
)

// listedEngine is an engine that lists one exited container of this node.
type listedEngine struct {
	container.Runtime
	name, nodeID string
}

func (e listedEngine) Name() string                { return e.name }
func (e listedEngine) Check(context.Context) error { return nil }
func (e listedEngine) Containers(context.Context, string) ([]container.Held, error) {
	return []container.Held{{Name: e.name + "-old", State: "exited", FinishedAt: time.Now().Add(-48 * time.Hour),
		Labels: map[string]string{container.NodeIDLabel: e.nodeID}}}, nil
}
func (listedEngine) Volumes(context.Context) ([]container.HeldVolume, error) { return nil, nil }
func (listedEngine) Images(context.Context) ([]container.HeldImage, error)   { return nil, nil }
func (listedEngine) RemoveImageID(context.Context, string) error             { return nil }

// The sweep covers every driver engine the node offers that lists what it holds.
func TestSweepEveryInventoryEngine(t *testing.T) {
	t.Setenv("OP_CONTAINER", "")
	state := t.TempDir()
	id, err := authz.NodeID(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := hosts.Save(state, hosts.File{Hosts: []hosts.Host{{Name: hosts.Local, Kind: hosts.KindLocal,
		Isolation: &hosts.Isolation{Minimum: "container", Offers: map[string]string{"container": "driver:docker", "vm": "driver:cloudhv"}}}}}); err != nil {
		t.Fatal(err)
	}
	deps := base.Deps{StateDir: state, Runtimes: func(name string) (container.Runtime, error) {
		return listedEngine{name: name, nodeID: id}, nil
	}}
	s := newSweepService(deps, telemetry.NewJSONL(os.DevNull))
	res, err := s.sweep(context.Background(), true, 24*time.Hour)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	want := []string{"driver:cloudhv", "driver:docker"}
	if res.Runtime != strings.Join(want, ",") {
		t.Fatalf("swept %q with containers %+v, want every engine of %v", res.Runtime, res.Containers, want)
	}
	for _, name := range want {
		if !slices.ContainsFunc(res.Containers, func(it sweep.Item) bool { return it.Name == name+"-old" }) {
			t.Errorf("container %s-old of engine %s not swept: %+v", name, name, res.Containers)
		}
	}
}
