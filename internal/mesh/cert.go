package mesh

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"

	"barelyworkingcode/operator/internal/peernet"
)

// The methods below make the service the page's TLSProvider.

// current is the running tailnet, peernet.ErrJoining while a join runs, else peernet.ErrNoTailnet.
func (s *Service) current() (peernet.Network, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tailnet != nil {
		return s.tailnet, nil
	}
	if s.att != nil {
		select {
		case <-s.att.done:
		default:
			return nil, peernet.ErrJoining
		}
	}
	return nil, peernet.ErrNoTailnet
}

func (s *Service) Name() (string, error) {
	tn, err := s.current()
	if err != nil {
		return "", err
	}
	return certName(tn)
}

func (s *Service) Config() (*tls.Config, error) {
	tn, err := s.current()
	if err != nil {
		return nil, err
	}
	c, ok := tn.(peernet.Certs)
	if !ok {
		return nil, peernet.ErrNoHTTPS
	}
	return c.TLSConfig()
}

func (s *Service) Listen(port uint16) (net.Listener, error) {
	tn, err := s.current()
	if err != nil {
		return nil, err
	}
	return tn.Listen(port)
}

// Dial opens a connection to a tailnet address through the node's own tailnet stack.
func (s *Service) Dial(ctx context.Context, addr netip.Addr, port uint16) (net.Conn, error) {
	tn, err := s.current()
	if err != nil {
		return nil, err
	}
	return tn.Dial(ctx, addr, port)
}

func (s *Service) Prewarm(ctx context.Context) error {
	tn, err := s.current()
	if err != nil {
		return err
	}
	c, ok := tn.(peernet.Certs)
	if !ok {
		return peernet.ErrNoHTTPS
	}
	return c.PrewarmCert(ctx)
}

// Plain is the node's name on the running network when that network needs no TLS (peernet.Plain), else false.
func (s *Service) Plain() (string, bool) {
	tn, err := s.current()
	if err != nil {
		return "", false
	}
	if p, ok := tn.(peernet.Plain); ok {
		if name := p.PlainName(); name != "" {
			return name, true
		}
	}
	return "", false
}

// OnReady registers fn to run each time the tailnet comes up, on the join's goroutine.
func (s *Service) OnReady(fn func()) {
	s.mu.Lock()
	s.onReady = append(s.onReady, fn)
	s.mu.Unlock()
}

// WhoIs names the device behind a connection to the tailnet listener.
func (s *Service) WhoIs(ctx context.Context, remoteAddr string) (peernet.Identity, error) {
	tn, err := s.current()
	if err != nil {
		return peernet.Identity{}, err
	}
	return tn.WhoIs(ctx, remoteAddr)
}

// OwnerLogin is the login the node accepts as its owner, "" when unset.
func (s *Service) OwnerLogin() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.OwnerLogin
}

// SelfAddr is this node's tailnet address, peernet.ErrJoining or peernet.ErrNoTailnet when there is none.
func (s *Service) SelfAddr() (netip.Addr, error) {
	if _, err := s.current(); err != nil {
		return netip.Addr{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.self.Addr, nil
}

// ErrKind names why the tailnet has no certificate name, for packages that cannot import mesh:
// "joining", "no-tailnet", "no-magicdns", "no-https", or "" for any other error.
func (s *Service) ErrKind(err error) string {
	switch {
	case errors.Is(err, peernet.ErrJoining):
		return "joining"
	case errors.Is(err, peernet.ErrNoTailnet):
		return "no-tailnet"
	case errors.Is(err, peernet.ErrNoMagicDNS):
		return "no-magicdns"
	case errors.Is(err, peernet.ErrNoHTTPS):
		return "no-https"
	}
	return ""
}

// certName is the network's HTTPS name; a network without certificates has none, as a tailnet with HTTPS off.
func certName(tn peernet.Network) (string, error) {
	c, ok := tn.(peernet.Certs)
	if !ok {
		return "", peernet.ErrNoHTTPS
	}
	return c.CertName()
}
