package notify

import (
	"context"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/notify"
)

// MeshSource adapts the mesh service to notify.Source. internal/notify imports internal/mesh,
// so the adapter sits in a package that imports both.
type MeshSource struct{ Svc *mesh.Service }

func (m MeshSource) Nodes(ctx context.Context, skip map[string]bool) ([]notify.Node, error) {
	peers, err := m.Svc.NotifyPeers(ctx, skip)
	if err != nil {
		return nil, err
	}
	nodes := make([]notify.Node, len(peers))
	for i, p := range peers {
		nodes[i] = notify.Node{ID: p.ID, Name: p.Name, Roles: p.Roles}
	}
	return nodes, nil
}

func (m MeshSource) Dial(ctx context.Context, node string) (*client.Conn, error) {
	return m.Svc.DialPeer(ctx, node)
}
