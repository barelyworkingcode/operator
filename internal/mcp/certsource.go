package mcp

import (
	"crypto/tls"
	"errors"
)

// serverConfig serves the tailnet certificate. It asks the provider on every handshake: after a Suspend and
// Resume the node builds a new tailnet, and a config taken once would keep the closed one's certificate source.
func serverConfig(p TLSProvider) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(hi *tls.ClientHelloInfo) (*tls.Certificate, error) {
			c, err := p.Config()
			if err != nil {
				return nil, err
			}
			if c.GetCertificate != nil {
				return c.GetCertificate(hi)
			}
			if len(c.Certificates) == 0 {
				return nil, errors.New("no certificate")
			}
			return &c.Certificates[0], nil
		},
	}
}
