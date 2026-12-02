package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/protocol"
)

const MaxWorkersCeiling = 64

const LimitsHint = "fix or delete ~/.op/node/limits.json"

type Limits struct {
	MaxWorkers int `json:"max_workers"`
}

type MaxWorkersSetting struct {
	MaxWorkers int `json:"max_workers"`
}

type MaxWorkersSetResult struct {
	MaxWorkers int `json:"max_workers"`
	Previous   int `json:"previous"`
}

type SlotSource func(context.Context) (protocol.Slots, bool, error)

func WorkerLimitError(name string, s protocol.Slots) *protocol.Error {
	if name == "" {
		name = "this node"
	}
	return &protocol.Error{
		Code:    protocol.CodeWorkerLimit,
		Message: fmt.Sprintf("%s is at its worker limit: %d of %d slots in use", name, s.Used, s.Limit),
		Hint:    "run: op node ls, and start on a node with a free slot",
	}
}

func WorkerSlotCountError(err error) *protocol.Error {
	return &protocol.Error{
		Code:    protocol.CodeFailed,
		Message: fmt.Sprintf("cannot count this node's worker slots: %v", err),
		Hint:    "fix or restore ~/.op/hosts.json, then start again",
	}
}

func ReadLimits(stateDir string) (Limits, error) {
	path := filepath.Join(stateDir, "node", "limits.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Limits{}, nil
	}
	if err != nil {
		return Limits{}, err
	}
	var fields map[string]json.RawMessage
	var n int
	if json.Unmarshal(data, &fields) != nil || len(fields) != 1 ||
		json.Unmarshal(fields["max_workers"], &n) != nil || n < 1 || n > MaxWorkersCeiling {
		return Limits{}, fmt.Errorf("%s must contain only max_workers with an integer from 1 to %d", path, MaxWorkersCeiling)
	}
	return Limits{MaxWorkers: n}, nil
}

func SetMaxWorkers(stateDir string, n int) (previous int, err error) {
	if n < 0 || n > MaxWorkersCeiling {
		return 0, fmt.Errorf("max_workers must be an integer from 1 to %d or 0 for off", MaxWorkersCeiling)
	}
	limits, err := ReadLimits(stateDir)
	if err != nil {
		return 0, err
	}
	path := filepath.Join(stateDir, "node", "limits.json")
	if n > 0 {
		err = atomicfile.WriteJSON(path, Limits{MaxWorkers: n}, 0o600)
	} else if err = os.Remove(path); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return limits.MaxWorkers, err
}
