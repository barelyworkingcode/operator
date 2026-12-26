package page

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/vault"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/page"
	"barelyworkingcode/operator/internal/peerworkers"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/state"
)

// Source is the page's source: this node over its socket, and the tailnet peers through the mesh
// service. internal/page does not import internal/mesh, so the adapter sits where both can be imported.
type Source struct {
	Local    *page.LocalSource
	mesh     *mesh.Service
	stateDir string
	deps     base.Deps
}

func NewSource(deps base.Deps, svc *mesh.Service) Source {
	return Source{Local: page.NewLocalSource(deps.StateDir, DialNode), mesh: svc, stateDir: deps.StateDir, deps: deps}
}

// Nodes is this node, then the tailnet peers. A container host is a peer like any other: it is listed
// once it has joined the tailnet, and the page reaches it there.
func (p Source) Nodes(ctx context.Context) ([]page.Node, error) {
	return p.addPeers(ctx, []page.Node{p.Local.Self()}), nil
}

func (p Source) addPeers(ctx context.Context, nodes []page.Node) []page.Node {
	conn, err := p.Local.Dial(ctx, hosts.Local)
	if err != nil {
		return nodes
	}
	defer conn.Close()
	var res mesh.PeersResult
	if err := conn.Call(ctx, "mesh.peers", struct{}{}, &res); err != nil {
		return nodes // this node is not on a tailnet, or it is not up yet: no peers to show
	}
	file, _ := hosts.Load(p.stateDir)
	online := func(name string) bool {
		return slices.ContainsFunc(res.Peers, func(q mesh.PeerInfo) bool { return q.State == "online" && q.Name == name })
	}
	// parentOf is the node that runs the container name: the node recorded in peer-workers.json when it
	// is this node or an online peer, else the one online peer whose hello lists name. Two claimants: none.
	parentOf := func(name string) string {
		if r, ok, _ := peerworkers.Find(p.stateDir, name); ok && r.Node != name && (r.Node == p.Local.Self().Name || online(r.Node)) {
			return r.Node
		}
		var found string
		for _, q := range res.Peers {
			if q.State == "online" && q.Name != name && slices.Contains(q.Containers, name) {
				if found != "" && found != q.Name {
					return ""
				}
				found = q.Name
			}
		}
		return found
	}
	for _, peer := range mesh.VisiblePeers(res.Peers, func(n string) bool { return hosts.KnowsPeer(file.Hosts, n) }, time.Now()) {
		if peer.Duplicate {
			if i := slices.IndexFunc(nodes, func(n page.Node) bool { return n.Name == peer.Name && n.Duplicate }); i >= 0 {
				nodes[i].Devices = append(nodes[i].Devices, peer.Device)
				continue
			}
		}
		if slices.ContainsFunc(nodes, func(n page.Node) bool { return n.Name == peer.Name }) {
			continue
		}
		n := page.Node{
			Name: peer.Name, Kind: "node", OS: peer.OS, Online: peer.State == "online",
			Roles: peer.Roles,
		}
		if peer.Duplicate {
			n.Online, n.Duplicate, n.Devices = false, true, []string{peer.Device}
		}
		if i := slices.IndexFunc(file.Hosts, func(h hosts.Host) bool {
			return h.Kind == hosts.KindContainer && (h.Name == peer.Name || h.TailnetName() == peer.Name)
		}); i >= 0 {
			n.Kind, n.Parent, n.RuntimeKind = hosts.KindContainer, p.Local.Self().Name, file.RuntimeKind(file.Hosts[i])
		} else if h, ok := file.Find(peer.Name); ok && h.Kind != hosts.KindLocal {
			n.Kind = h.Kind
		} else if parent := parentOf(peer.Name); parent != "" {
			n.Kind, n.Parent = hosts.KindContainer, parent
			if j := slices.IndexFunc(res.Peers, func(q mesh.PeerInfo) bool { return q.Name == parent && q.State == "online" }); j >= 0 {
				n.RuntimeKind = res.Peers[j].ContainerKinds[peer.Name]
			}
		}
		if !n.Online && peer.LastSeen != nil {
			t := peer.LastSeen.UTC().Truncate(time.Second)
			n.LastSeen = &t
		}
		nodes = append(nodes, n)
	}
	return nodes
}

func (p Source) Dial(ctx context.Context, node string) (*client.Conn, error) {
	if node == hosts.Local {
		return p.Local.Dial(ctx, node)
	}
	return p.mesh.DialPeer(ctx, node)
}

func (p Source) HasBoundSecrets(ctx context.Context, node string) (bool, error) {
	return vault.HostHoldsSecrets(p.deps, node)
}

func (p Source) BoundSecrets(ctx context.Context, node string) ([]session.Secret, error) {
	return vault.BoundSecrets(p.deps, node)
}

func (p Source) ProjectSecrets(_ context.Context, proj project.Project) ([]session.Secret, error) {
	return vault.WorkerSecrets(p.deps, []project.Project{proj}, proj.Name)
}

func (p Source) WorkerJoinKey(ctx context.Context) (string, bool, error) {
	return vault.WorkerJoinKey(ctx, p.deps)
}

// Stamp moves when a peer changes or the hosts file changes. A failed peer stamp leaves its part empty.
func (p Source) Stamp(ctx context.Context) (string, error) {
	peers, _ := p.mesh.PeerStamp(ctx)
	b, _ := os.ReadFile(hosts.Path(p.stateDir))
	h := sha256.New()
	h.Write(b)
	return peers + "|" + hex.EncodeToString(h.Sum(nil)[:8]), nil
}

// DialNode is the node dial that notify and page use; they sit below internal/node.
func DialNode(ctx context.Context, stateDir string) (*net.UnixConn, error) {
	return node.Dial(ctx, stateDir)
}

// MeshNodeName is the tailnet name once the node has joined.
func MeshNodeName(stateDir string) (string, bool) {
	cfg, ok, err := mesh.LoadConfig(stateDir)
	if err != nil || !ok {
		return "", false
	}
	return cfg.Name, true
}

// Base is the page's address for a notification, read at each send; "" when none is set. An
// explicit base wins. With tls tailnet and no base, it is the node's tailnet HTTPS address; a tailnet
// that gives no name yet leaves it "".
func Base(tailnetName func() (string, error)) func() string {
	return func() string {
		dir, err := state.Dir()
		if err != nil {
			return ""
		}
		cfg, ok, err := page.LoadConfig(dir)
		switch {
		case err != nil || !ok:
			return ""
		case cfg.Base != "":
			return cfg.BaseURL()
		case cfg.TLS == page.TLSTailnet && tailnetName != nil:
			if name, err := tailnetName(); err == nil && name != "" {
				return cfg.TailnetURL(name)
			}
		}
		return ""
	}
}
