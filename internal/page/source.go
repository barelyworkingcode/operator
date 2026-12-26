package page

import (
	"context"
	"runtime"
	"time"

	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/transport"
)

type Node struct {
	Name     string     `json:"name"`
	Kind     string     `json:"kind"` // local | container | node
	OS       string     `json:"os,omitempty"`
	Online   bool       `json:"online"`
	LastSeen *time.Time `json:"last_seen,omitempty"`
	Roles    []string   `json:"roles,omitempty"`
	Parent   string     `json:"parent,omitempty"` // the host a container node runs on; set only for kind container
	// RuntimeKind is container or vm for a kind container node whose host knows it.
	RuntimeKind string   `json:"runtime_kind,omitempty"`
	Duplicate   bool     `json:"duplicate,omitempty"` // two online devices answer to this name; Online is then false
	Devices     []string `json:"devices,omitempty"`
	OpVersion   string   `json:"op_version,omitempty"` // set on the local node only
}

// Source names the nodes the page shows and connects to each as an operator.
type Source interface {
	Nodes(ctx context.Context) ([]Node, error)
	Dial(ctx context.Context, node string) (*client.Conn, error)
}

// LaunchSecrets supplies server-side bindings and worker join keys for remote launches.
type LaunchSecrets interface {
	HasBoundSecrets(ctx context.Context, node string) (bool, error)
	BoundSecrets(ctx context.Context, node string) ([]session.Secret, error)
	ProjectSecrets(ctx context.Context, p project.Project) ([]session.Secret, error)
	WorkerJoinKey(ctx context.Context) (string, bool, error)
}

// LocalSource is this node, over its own socket.
type LocalSource struct {
	stateDir, credential string
	dial                 transport.DialNode
}

func NewLocalSource(stateDir string, dial transport.DialNode) *LocalSource {
	return &LocalSource{stateDir: stateDir, dial: dial}
}

// SetCredential sets the page credential the node minted; every hello this source sends carries it.
func (l *LocalSource) SetCredential(c string) { l.credential = c }

func (l *LocalSource) Self() Node {
	return Node{Name: hosts.Local, Kind: hosts.KindLocal, OS: runtime.GOOS, Online: true, OpVersion: buildinfo.Version}
}

func (l *LocalSource) Nodes(context.Context) ([]Node, error) { return []Node{l.Self()}, nil }

func (l *LocalSource) Dial(ctx context.Context, _ string) (*client.Conn, error) {
	return client.ConnectHello(ctx, transport.NodeSocket(l.stateDir, l.dial), telemetry.NewTrace(), protocol.Hello{Channel: protocol.ChannelPage, Credential: l.credential})
}
