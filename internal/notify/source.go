package notify

import (
	"context"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/transport"
)

const RoleNotify = "notify"

// Node's ID is what keeps one follower across a rename; it defaults to Name.
type Node struct {
	ID    string
	Name  string
	Roles []string
}

// Source names the nodes whose events the notifier follows, and connects to them as an operator.
type Source interface {
	Nodes(ctx context.Context, skip map[string]bool) ([]Node, error)
	Dial(ctx context.Context, node string) (*client.Conn, error)
}

// LocalSource is this node, over its own socket. Its name is the tailnet name once joined, else local.
type LocalSource struct {
	stateDir string
	dial     transport.DialNode
	nodeName func(stateDir string) (string, bool)
}

// NewLocalSource dials with dial; nodeName gives the tailnet name once the node has joined, else false.
func NewLocalSource(stateDir string, dial transport.DialNode, nodeName func(stateDir string) (string, bool)) *LocalSource {
	return &LocalSource{stateDir: stateDir, dial: dial, nodeName: nodeName}
}

func (l *LocalSource) Name() string {
	if l.nodeName != nil {
		if name, ok := l.nodeName(l.stateDir); ok {
			return name
		}
	}
	return hosts.Local
}

func (l *LocalSource) Nodes(context.Context, map[string]bool) ([]Node, error) {
	return []Node{{ID: hosts.Local, Name: l.Name()}}, nil
}

func (l *LocalSource) Dial(ctx context.Context, _ string) (*client.Conn, error) {
	return client.Connect(ctx, transport.NodeSocket(l.stateDir, l.dial), telemetry.NewTrace())
}
