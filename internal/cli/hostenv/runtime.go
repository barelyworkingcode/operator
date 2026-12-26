package hostenv

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/driver"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/workers"
)

// ResolveRuntime returns the runtime called name.
func ResolveRuntime(deps base.Deps, name string) (container.Runtime, error) {
	rt, err := deps.Runtimes(name)
	if err != nil {
		return nil, base.Failed("run: op help host", "%v", err)
	}
	return rt, nil
}

// NoRecord is the refusal of a node whose row holds no isolation record: exit 5, nothing is made, and no start falls back to the host.
func NoRecord() *base.Error {
	return &base.Error{Code: base.CodeRuntimeUnavailable, Message: "this node has no isolation record",
		Hint: "on the chief: op node set <name|local> --isolation host|container|vm --offers container=<engine>,vm=<engine>"}
}

// NodeRuntime is the engine for a new container, read from this node's isolation record: the level is the
// stronger of asked and the record's minimum, and the engine is the one the record names for it. A node with
// no record, or a level with no engine, is refused (exit 5) before anything is made. Callers ask for
// container or vm.
func NodeRuntime(deps base.Deps, asked workers.Mode) (container.Runtime, error) {
	iso, err := workers.Record(deps.StateDir)
	if errors.Is(err, workers.ErrNoRecord) {
		return nil, NoRecord()
	}
	if err != nil {
		return nil, base.Failed("run: op node show local", "%v", err)
	}
	need := asked
	engine := ""
	if iso != nil {
		if min := workers.Mode(iso.Minimum); min.Stronger(need) {
			need = min
		}
		engine = iso.Offers[string(need)]
	}
	if engine == "" {
		return nil, &base.Error{Code: base.CodeRuntimeUnavailable, Message: "this node does not offer " + string(need) + " isolation",
			Hint: "on the chief: op node set <name> --isolation <mode> --offers " + string(need) + "=<engine>"}
	}
	rt, err := ResolveRuntime(deps, engine)
	if err != nil {
		return nil, err
	}
	if _, isDriver := driver.ParseEngine(engine); isDriver {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := rt.Check(ctx); err != nil {
			return nil, HostRuntimeError(rt, err)
		}
		if vm := rt.Capabilities().Isolation == container.IsolationVM; vm != (need == workers.VM) {
			return nil, &base.Error{
				Code:    base.CodeRuntimeUnavailable,
				Message: fmt.Sprintf("driver %s reports %s isolation, cannot satisfy %s offer", engine, rt.Capabilities().Isolation, need),
				Hint:    "update the driver script or run on the chief: op node set <name> --isolation <mode> --offers " + string(need) + "=<engine>",
			}
		}
	}
	return rt, nil
}

// RetiredRow is the refusal of a verb that needs the engine of a host row naming a retired engine. Only op container rm works on it.
func RetiredRow(host, engine string) *base.Error {
	return base.Failed("run: op container rm "+host, "host %q uses engine %s, which was removed from op", host, engine)
}

// HostRuntime is the runtime of a container host: the one hosts.json records.
func HostRuntime(deps base.Deps, h hosts.Host) (container.Runtime, error) {
	var c hosts.Container
	if h.Container != nil {
		c = *h.Container
	}
	if container.Retired(c.RuntimeName()) {
		return nil, RetiredRow(h.Name, c.RuntimeName())
	}
	return ResolveRuntime(deps, c.RuntimeName())
}

// RuntimeArch is the architecture of the runtime's images, or op's own when the runtime does not answer.
func RuntimeArch(ctx context.Context, rt container.Runtime) string {
	if arch, err := rt.Arch(ctx); err == nil {
		return arch
	}
	return runtime.GOARCH
}

// RuntimeCheck runs Check and words a failure as exit 5 in the runtime's own terms.
func RuntimeCheck(ctx context.Context, rt container.Runtime) error {
	if err := rt.Check(ctx); err != nil {
		return HostRuntimeError(rt, err)
	}
	return nil
}

func UnavailableHint(rt container.Runtime, err error) string {
	if errors.Is(err, container.ErrNotInstalled) {
		return rt.Advice(container.AdviceInstall, "")
	}
	return rt.Advice(container.AdviceStart, "")
}

// ForEachInventory visits every active driver:* engine configured on this node; inv is nil if rt lacks Inventory.
func ForEachInventory(deps base.Deps, fn func(name string, rt container.Runtime, inv container.Inventory) error) error {
	for _, name := range activeDriverEngines(deps) {
		rt, err := deps.Runtimes(name)
		if err != nil {
			continue
		}
		inv, _ := rt.(container.Inventory)
		if err := fn(name, rt, inv); err != nil {
			return err
		}
	}
	return nil
}

func activeDriverEngines(deps base.Deps) []string {
	seen := map[string]bool{}
	var out []string
	add := func(engine string) {
		if _, ok := driver.ParseEngine(engine); ok && !seen[engine] {
			seen[engine] = true
			out = append(out, engine)
		}
	}
	if iso, err := workers.Record(deps.StateDir); err == nil && iso != nil {
		for _, engine := range iso.Offers {
			add(engine)
		}
	}
	if hf, err := hosts.Load(deps.StateDir); err == nil {
		for _, h := range hf.Hosts {
			if h.Kind == hosts.KindContainer && h.Container != nil {
				add(h.Container.RuntimeName())
			}
		}
	}
	slices.Sort(out)
	return out
}
