package transport

import (
	"context"
	"fmt"
	"net"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
)

// DialNode connects to the node whose state folder is given. cmd/op sets it from internal/node,
// which this package sits below.
type DialNode func(ctx context.Context, stateDir string) (*net.UnixConn, error)

type Factory func(h hosts.Host) (Transport, error)

// Options holds what the factory needs: Self is the running op, symlinks resolved.
type Options struct {
	Runtimes container.Resolver
	Self     string
	StateDir string
	Dial     DialNode
}

// NewFactory builds the transport for a host.
func NewFactory(o Options) Factory {
	return func(h hosts.Host) (Transport, error) {
		switch h.Kind {
		case hosts.KindLocal:
			return local{self: o.Self, dial: o.Dial}, nil
		case hosts.KindContainer:
			name, hostKey := "", ""
			if h.Container != nil {
				name, hostKey = h.Container.RuntimeName(), h.Container.HostKey
			}
			rt, err := o.Runtimes(name)
			if err != nil {
				return nil, fmt.Errorf("host %q: %w", h.Name, err)
			}
			return newContainerExec(rt, h.Name, h.Container != nil && h.Container.NodeMain, hostKey), nil
		case hosts.KindNode:
			return nil, fmt.Errorf("host %q is a node: it is reached over the tailnet", h.Name)
		default:
			return nil, fmt.Errorf("host %q: no transport for kind %q yet", h.Name, h.Kind)
		}
	}
}
