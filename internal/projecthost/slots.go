package projecthost

import (
	"context"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/protocol"
)

func LiveWorkerContainers(ctx context.Context, stateDir string, rts container.Resolver) (int, error) {
	file, err := hosts.Load(stateDir)
	if err != nil {
		return 0, err
	}
	byRuntime := map[string][]string{}
	for _, h := range file.Hosts {
		if h.Kind == hosts.KindContainer && h.Container != nil && h.Container.Worker {
			name := h.Container.RuntimeName()
			if container.Retired(name) {
				continue // op cannot run a worker on a retired engine
			}
			byRuntime[name] = append(byRuntime[name], h.Name)
		}
	}

	used := 0
	for name, names := range byRuntime {
		rt, err := rts(name)
		if err != nil {
			used += len(names)
			continue
		}
		rows, err := rt.List(ctx, names)
		if err != nil {
			used += len(names)
			continue
		}
		for _, row := range rows {
			if row.State == "running" {
				used++
			}
		}
	}
	return used, nil
}

// Slots counts running container and VM workers against the node's limit. Host sessions take no slot.
func Slots(ctx context.Context, stateDir string, rts container.Resolver) (protocol.Slots, bool, error) {
	limits, err := node.ReadLimits(stateDir)
	if err != nil || limits.MaxWorkers == 0 {
		return protocol.Slots{}, false, err
	}
	used, err := LiveWorkerContainers(ctx, stateDir, rts)
	if err != nil {
		return protocol.Slots{}, false, node.WorkerSlotCountError(err)
	}
	return protocol.Slots{Limit: limits.MaxWorkers, Used: used}, true, nil
}
