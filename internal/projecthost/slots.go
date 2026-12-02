package projecthost

import (
	"context"
	"errors"
	"fmt"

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

type SlotGate struct {
	StateDir    string
	Runtimes    container.Resolver
	HostWorkers func() int
	NodeName    func() string
}

func (g SlotGate) Slots(ctx context.Context) (protocol.Slots, bool, error) {
	limits, err := node.ReadLimits(g.StateDir)
	if err != nil || limits.MaxWorkers == 0 {
		return protocol.Slots{}, false, err
	}
	used, err := LiveWorkerContainers(ctx, g.StateDir, g.Runtimes)
	if err != nil {
		return protocol.Slots{}, false, node.WorkerSlotCountError(err)
	}
	return protocol.Slots{Limit: limits.MaxWorkers, Used: used + g.HostWorkers()}, true, nil
}

func (g SlotGate) Admit(ctx context.Context) (release func(), err error) {
	limits, err := node.ReadLimits(g.StateDir)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: node.LimitsHint}
	}
	if limits.MaxWorkers == 0 {
		return func() {}, nil
	}
	unlock, err := Lock(ctx, g.StateDir)
	if err != nil {
		return nil, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("cannot take the launch lock: %v", err),
			Hint: "check that the node's state folder is writable, then try again",
		}
	}
	s, ok, err := g.Slots(ctx)
	if err != nil {
		unlock()
		var refusal *protocol.Error
		if errors.As(err, &refusal) {
			return nil, refusal
		}
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: node.LimitsHint}
	}
	if ok && s.Used >= s.Limit {
		unlock()
		return nil, node.WorkerLimitError(g.NodeName(), s)
	}
	return unlock, nil
}
