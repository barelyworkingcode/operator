// Package peernet is how nodes reach each other: the Network interface and the types its
// implementations share. internal/peernet/tsnet is the Tailscale implementation.
package peernet

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"time"
)

type Identity struct {
	Device, Login string
	Tags          []string
	Addr          netip.Addr
	ID            string // Tailscale's stable node id
	Shared        bool   // the device is shared in from another tailnet
}

type Peer struct {
	Identity
	Online   *bool
	LastSeen *time.Time
}

type JoinSpec struct {
	Dir, Hostname, ControlURL, AuthKey string
	Ephemeral                          bool
	Tags                               []string
}

// ErrExists is Up on a device name whose node still runs on the network.
var ErrExists = errors.New("a node with that name is already on this network")

// The reasons the node has no certificate name. ErrJoining is not a refusal: a join still runs.
var (
	ErrNoTailnet  = errors.New("this node is on no tailnet")
	ErrNoMagicDNS = errors.New("MagicDNS is off on the tailnet")
	ErrNoHTTPS    = errors.New("HTTPS is off on the tailnet")
	ErrJoining    = errors.New("the node is still joining the tailnet")
)

// Network is one way nodes reach each other: listen, dial, discovery and the peer's identity.
type Network interface {
	// Up returns once the node runs on the network. It calls authURL with each login link.
	Up(ctx context.Context, spec JoinSpec, authURL func(string)) (Identity, error)
	Listen(port uint16) (net.Listener, error)
	WhoIs(ctx context.Context, remoteAddr string) (Identity, error)
	Peers(ctx context.Context) ([]Peer, error)
	Dial(ctx context.Context, addr netip.Addr, port uint16) (net.Conn, error)
	Close() error
}

// Certs is optional: a network that can serve HTTPS under a name.
type Certs interface {
	// CertName is the node's DNS name, read from the running node. It returns ErrNoMagicDNS or ErrNoHTTPS.
	CertName() (string, error)
	// TLSConfig serves the certificate, fetched on each handshake.
	TLSConfig() (*tls.Config, error)
	// PrewarmCert fetches the certificate now, so the first handshake does not carry the issue.
	PrewarmCert(ctx context.Context) error
}

// Leaver is optional: a network whose membership outlives the process.
type Leaver interface {
	Logout(ctx context.Context) error
}

// Forgetter is optional: a network with no server to delete the node from, whose record the node removes itself.
type Forgetter interface {
	Forget() error
}
