// Package runtimes makes the container runtime of an engine name. Every engine is an external driver:<name>.
package runtimes

import (
	"fmt"
	"sync"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/container/execdriver"
	"barelyworkingcode/operator/internal/driver"
	"barelyworkingcode/operator/internal/state"
)

// New returns a resolver that makes an engine once, on first use, using the default state folder.
func New() container.Resolver {
	stateDir, _ := state.Dir()
	return NewIn(stateDir)
}

// NewIn returns a resolver that makes an engine once, on first use, resolving external driver:<name>
// engines from stateDir. A retired engine name and an unknown one are refused.
func NewIn(stateDir string) container.Resolver {
	var mu sync.Mutex
	made := map[string]container.Runtime{}
	return func(name string) (container.Runtime, error) {
		mu.Lock()
		defer mu.Unlock()
		if rt, ok := made[name]; ok {
			return rt, nil
		}
		if drv, ok := driver.ParseEngine(name); ok {
			rt := execdriver.New(drv, stateDir)
			made[name] = rt
			return rt, nil
		}
		if container.Retired(name) {
			return nil, container.RetiredEngine(name)
		}
		return nil, fmt.Errorf("%w: %q is not driver:<name>", container.ErrUnknownRuntime, name)
	}
}
