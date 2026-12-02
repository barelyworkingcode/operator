package node

import (
	"context"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/workers"
)

// VMEngineStatus is whether the engine this node's VM workers run in is ready, and if not, the missing piece and its fix.
type VMEngineStatus struct {
	Engine  string `json:"engine"`
	Ready   bool   `json:"ready"`
	Problem string `json:"problem,omitempty"`
}

// vmEngineStatus checks the engine the node's record names for vm, on a node whose minimum is vm.
// Any other node has no such engine to check, and gets nil.
func vmEngineStatus(ctx context.Context, deps base.Deps, mode workers.Mode) *VMEngineStatus {
	if mode != workers.VM {
		return nil
	}
	iso, err := workers.Record(deps.StateDir)
	if err != nil || iso == nil {
		return &VMEngineStatus{Problem: "this node has no isolation record"}
	}
	st := &VMEngineStatus{Engine: iso.Offers[string(workers.VM)]}
	if st.Engine == "" {
		st.Problem = "this node does not offer vm isolation"
		return st
	}
	rt, err := deps.Runtimes(st.Engine)
	if err == nil {
		err = rt.Check(ctx)
	}
	if err != nil {
		st.Problem = err.Error()
		return st
	}
	st.Ready = true
	return st
}
