package node

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/workers"
)

type WorkDirSetting struct {
	WorkDir string `json:"work_dir"`
}

type WorkDirSetResult struct {
	WorkDir  string `json:"work_dir"`
	Previous string `json:"previous"`
}

type sessionCloser interface {
	ReasonCloser
	Reopener
	SessionCounter
}

func nodeSetHandler(stateDir string, sessions sessionCloser, logger telemetry.Logger) serve.Handler {
	var mu sync.Mutex
	return func(ctx context.Context, req serve.Request) (any, error) {
		var fields map[string]json.RawMessage
		err := json.Unmarshal(req.Params, &fields)
		if err != nil || len(fields) != 1 {
			return nil, &protocol.Error{
				Code:    protocol.CodeBadParams,
				Message: `node.set params take one key: {"max_workers":…}, {"mem_log":…} or {"work_dir":…}`,
				Hint:    "run: op help node set",
			}
		}
		if raw, ok := fields["max_workers"]; ok {
			var n *int
			if json.Unmarshal(raw, &n) != nil || n == nil || *n < 0 || *n > MaxWorkersCeiling {
				return nil, &protocol.Error{
					Code: protocol.CodeBadParams, Message: fmt.Sprintf("max_workers must be an integer from 1 to %d or 0 for off", MaxWorkersCeiling),
					Hint: "run: op help node set",
				}
			}
			mu.Lock()
			defer mu.Unlock()
			prev, err := SetMaxWorkers(stateDir, *n)
			if err != nil {
				return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: LimitsHint}
			}
			return MaxWorkersSetResult{MaxWorkers: *n, Previous: prev}, nil
		}
		if raw, ok := fields["mem_log"]; ok {
			var on *bool
			if json.Unmarshal(raw, &on) != nil || on == nil {
				return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "mem_log must be true or false", Hint: "run: op node set mem-log on"}
			}
			mu.Lock()
			defer mu.Unlock()
			prev, err := SetMemLog(stateDir, *on)
			if err != nil {
				return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "fix or delete ~/.op/node/memlog.json"}
			}
			return MemLogSetResult{MemLog: *on, Previous: prev}, nil
		}
		if raw, ok := fields["work_dir"]; ok {
			var path *string
			if json.Unmarshal(raw, &path) != nil || path == nil || *path == "" {
				return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "work_dir must be a path", Hint: "run: op help node set"}
			}
			resolved, err := workers.ResolveWorkDir(*path)
			if err != nil {
				return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: err.Error(), Hint: "run: op help node set"}
			}
			mu.Lock()
			defer mu.Unlock()
			prev, err := workers.SetWorkDir(stateDir, *path)
			if err != nil {
				return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "fix or delete ~/.op/workers.json"}
			}
			return WorkDirSetResult{WorkDir: resolved, Previous: prev}, nil
		}
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "unknown node.set key", Hint: "run: op help node set"}
	}
}
