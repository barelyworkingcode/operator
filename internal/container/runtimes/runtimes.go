// Package runtimes holds the container runtimes op can drive and makes one by name.
package runtimes

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/container/apple"
	"barelyworkingcode/operator/internal/container/cloudhv"
	"barelyworkingcode/operator/internal/container/docker"
	"barelyworkingcode/operator/internal/container/krun"
)

// engines is the registry: each engine op can drive, by name, with the function that makes it.
// A second engine adds one line here and its name to container.Known.
var engines = map[string]func() container.Runtime{
	container.Docker:  func() container.Runtime { return docker.New() },
	container.Apple:   func() container.Runtime { return apple.New() },
	container.CloudHV: func() container.Runtime { return cloudhv.New() },
	container.Krun:    func() container.Runtime { return krun.New() },
}

// onlyOn lists the operating systems an engine runs on; an engine not listed runs on all of them.
var onlyOn = map[string][]string{
	container.Apple:   {"darwin"},
	container.CloudHV: {"linux"},
	container.Krun:    {"linux"},
}

func SupportsOS(name, goos string) bool {
	oses, limited := onlyOn[name]
	return !limited || slices.Contains(oses, goos)
}

// ServeLaunches makes this node the parent of every cloudhv VM of its account, so the VMs share its
// cgroup and its slice's limits whoever starts them. It runs on every Linux host node, whatever its
// workers setting, so a setting changed while the node runs never lets a VM start outside it. A
// guest's node launches none.
func ServeLaunches(ctx context.Context, stateDir string) (func(), error) {
	if runtime.GOOS != "linux" {
		return func() {}, nil
	}
	return cloudhv.NewIn(stateDir).ServeLaunches(ctx)
}

// New returns a resolver that makes an engine once, on first use.
func New() container.Resolver {
	var mu sync.Mutex
	made := map[string]container.Runtime{}
	return func(name string) (container.Runtime, error) {
		newRT, ok := engines[name]
		if !ok {
			return nil, fmt.Errorf("%w: %q is not %s", container.ErrUnknownRuntime, name, strings.Join(container.Known(), " or "))
		}
		mu.Lock()
		defer mu.Unlock()
		if rt, ok := made[name]; ok {
			return rt, nil
		}
		rt := newRT()
		made[name] = rt
		return rt, nil
	}
}
