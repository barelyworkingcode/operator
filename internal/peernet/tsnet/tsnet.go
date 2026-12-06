// Package tsnet runs the node's Tailscale client. It is the only package that imports tailscale.com.
package tsnet

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/logtail"
	"tailscale.com/net/netns"
	"tailscale.com/tsnet"

	"barelyworkingcode/operator/internal/peernet"
)

type tailnet struct {
	mu  sync.Mutex
	srv *tsnet.Server
}

var (
	_ peernet.Certs  = (*tailnet)(nil)
	_ peernet.Leaver = (*tailnet)(nil)
)

func New() peernet.Network {
	// Process-wide: op never uploads Tailscale's logs.
	logtail.Disable()
	return &tailnet{}
}

func (t *tailnet) server() (*tsnet.Server, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.srv == nil {
		return nil, errors.New("the tailnet is not up")
	}
	return t.srv, nil
}

func (t *tailnet) Up(ctx context.Context, spec peernet.JoinSpec, authURL func(string)) (peernet.Identity, error) {
	t.mu.Lock()
	if t.srv != nil {
		t.mu.Unlock()
		return peernet.Identity{}, errors.New("the tailnet is already up")
	}
	if spec.ControlURL != "" {
		// A control server on this machine or its container network is not reachable through the default interface.
		netns.SetEnabled(false)
	}
	srv := &tsnet.Server{
		Dir:           spec.Dir,
		Hostname:      spec.Hostname,
		ControlURL:    spec.ControlURL,
		AuthKey:       spec.AuthKey,
		Ephemeral:     spec.Ephemeral,
		AdvertiseTags: spec.Tags,
		Logf:          func(string, ...any) {},
		UserLogf:      func(string, ...any) {}, // its login line carries the link, which only op's stderr shows
	}
	t.srv = srv
	t.mu.Unlock()

	id, err := bringUp(ctx, srv, authURL)
	if err != nil {
		t.Close()
		return peernet.Identity{}, err
	}
	return id, nil
}

func bringUp(ctx context.Context, srv *tsnet.Server, authURL func(string)) (peernet.Identity, error) {
	lc, err := srv.LocalClient()
	if err != nil {
		return peernet.Identity{}, fmt.Errorf("start the tailnet client: %w", err)
	}
	watcher, err := lc.WatchIPNBus(ctx, ipn.NotifyInitialState)
	if err != nil {
		return peernet.Identity{}, fmt.Errorf("watch the tailnet client: %w", err)
	}
	defer watcher.Close()
	sent := ""
	for running := false; !running; {
		n, err := watcher.Next()
		if err != nil {
			if ctx.Err() != nil {
				return peernet.Identity{}, ctx.Err()
			}
			return peernet.Identity{}, fmt.Errorf("watch the tailnet client: %w", err)
		}
		if n.ErrMessage != nil {
			return peernet.Identity{}, fmt.Errorf("the tailnet client failed: %s", *n.ErrMessage)
		}
		if n.BrowseToURL != nil && *n.BrowseToURL != sent && authURL != nil {
			sent = *n.BrowseToURL
			authURL(sent)
		}
		running = n.State != nil && *n.State == ipn.Running
	}
	st, err := srv.Up(ctx)
	if err != nil {
		return peernet.Identity{}, err
	}
	return peerIdentity(st, st.Self), nil
}

func peerIdentity(st *ipnstate.Status, p *ipnstate.PeerStatus) peernet.Identity {
	if p == nil {
		return peernet.Identity{}
	}
	var tags []string
	if p.Tags != nil {
		tags = p.Tags.AsSlice()
	}
	id := peernet.Identity{Device: deviceName(p.DNSName, p.HostName), Tags: tags, ID: string(p.ID)}
	if len(tags) == 0 {
		id.Login = st.User[p.UserID].LoginName
	}
	for _, a := range p.TailscaleIPs {
		if !id.Addr.IsValid() || (a.Is4() && !id.Addr.Is4()) {
			id.Addr = a
		}
	}
	return id
}

// deviceName is the first label of the device's DNS name, which is the name the control server gave it.
func deviceName(dnsName, hostName string) string {
	if first, _, _ := strings.Cut(dnsName, "."); first != "" {
		return first
	}
	return hostName
}

func (t *tailnet) Listen(port uint16) (net.Listener, error) {
	srv, err := t.server()
	if err != nil {
		return nil, err
	}
	return srv.Listen("tcp", fmt.Sprintf(":%d", port))
}

func (t *tailnet) CertName() (string, error) {
	srv, err := t.server()
	if err != nil {
		return "", peernet.ErrNoTailnet
	}
	lc, err := srv.LocalClient()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := lc.Status(ctx)
	if err != nil {
		return "", fmt.Errorf("read the tailnet status: %w", err)
	}
	switch {
	case st.CurrentTailnet == nil:
		return "", peernet.ErrNoTailnet
	case !st.CurrentTailnet.MagicDNSEnabled:
		return "", peernet.ErrNoMagicDNS
	case len(st.CertDomains) == 0:
		return "", peernet.ErrNoHTTPS
	}
	return st.CertDomains[0], nil
}

func (t *tailnet) TLSConfig() (*tls.Config, error) {
	srv, err := t.server()
	if err != nil {
		return nil, err
	}
	lc, err := srv.LocalClient()
	if err != nil {
		return nil, err
	}
	return &tls.Config{GetCertificate: lc.GetCertificate, MinVersion: tls.VersionTLS12}, nil
}

func (t *tailnet) PrewarmCert(ctx context.Context) error {
	name, err := t.CertName()
	if err != nil {
		return err
	}
	srv, err := t.server()
	if err != nil {
		return err
	}
	lc, err := srv.LocalClient()
	if err != nil {
		return err
	}
	_, _, err = lc.CertPair(ctx, name)
	return err
}

func (t *tailnet) WhoIs(ctx context.Context, remoteAddr string) (peernet.Identity, error) {
	srv, err := t.server()
	if err != nil {
		return peernet.Identity{}, err
	}
	lc, err := srv.LocalClient()
	if err != nil {
		return peernet.Identity{}, err
	}
	who, err := lc.WhoIs(ctx, remoteAddr)
	if err != nil {
		return peernet.Identity{}, fmt.Errorf("identify %s: %w", remoteAddr, err)
	}
	if who.Node == nil {
		return peernet.Identity{}, fmt.Errorf("identify %s: no device", remoteAddr)
	}
	id := peernet.Identity{
		Device: deviceName(who.Node.Name, who.Node.ComputedName),
		Tags:   who.Node.Tags,
		ID:     string(who.Node.StableID),
		Shared: who.Node.Sharer != 0,
	}
	if len(id.Tags) == 0 && who.UserProfile != nil {
		id.Login = who.UserProfile.LoginName
	}
	if len(who.Node.Addresses) > 0 {
		id.Addr = who.Node.Addresses[0].Addr()
	}
	return id, nil
}

func (t *tailnet) Peers(ctx context.Context) ([]peernet.Peer, error) {
	srv, err := t.server()
	if err != nil {
		return nil, err
	}
	lc, err := srv.LocalClient()
	if err != nil {
		return nil, err
	}
	st, err := lc.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the tailnet status: %w", err)
	}
	peers := make([]peernet.Peer, 0, len(st.Peer))
	for _, p := range st.Peer {
		peer := peernet.Peer{Identity: peerIdentity(st, p)}
		online := p.Online
		peer.Online = &online
		if !p.LastSeen.IsZero() {
			seen := p.LastSeen
			peer.LastSeen = &seen
		}
		peers = append(peers, peer)
	}
	return filterPeers(peers), nil
}

func (t *tailnet) Dial(ctx context.Context, addr netip.Addr, port uint16) (net.Conn, error) {
	srv, err := t.server()
	if err != nil {
		return nil, err
	}
	return srv.Dial(ctx, "tcp", netip.AddrPortFrom(addr, port).String())
}

func (t *tailnet) Logout(ctx context.Context) error {
	srv, err := t.server()
	if err != nil {
		return err
	}
	lc, err := srv.LocalClient()
	if err != nil {
		return err
	}
	return lc.Logout(ctx)
}

func (t *tailnet) Close() error {
	t.mu.Lock()
	srv := t.srv
	t.srv = nil
	t.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Close()
}
