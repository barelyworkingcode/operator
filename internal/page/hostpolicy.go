package page

import (
	"net"
	"net/http"
	"strconv"
	"strings"
)

// tlsHosts is the HTTPS side of the Host policy: the tailnet name and its two ports, set when the tailnet listener starts.
type tlsHosts struct {
	name                 string
	tlsPort, tailnetPort int
}

// hostPolicy is the one place a Host header becomes an RP ID and an origin.
type hostPolicy struct {
	port string // the page's own port, for http://localhost
	tls  tlsHosts
}

// resolve returns the RP ID and origin for host, or ok=false when the policy does not allow it. Names compare
// case-insensitively. Plain HTTP allows only localhost:<page port>; TLS allows only the tailnet name.
func (p hostPolicy) resolve(host string, secure bool) (rpID, origin string, ok bool) {
	host = strings.ToLower(host)
	if !secure {
		if p.port != "" && host == "localhost:"+p.port {
			return "localhost", "http://" + host, true
		}
		return "", "", false
	}
	name := strings.ToLower(p.tls.name)
	if name == "" {
		return "", "", false
	}
	if host == name && p.tls.tailnetPort == 443 || host == name+":"+strconv.Itoa(p.tls.tailnetPort) || host == name+":"+strconv.Itoa(p.tls.tlsPort) {
		return name, "https://" + host, true
	}
	return "", "", false
}

func (p hostPolicy) allows(host string, secure bool) bool {
	_, _, ok := p.resolve(host, secure)
	return ok
}

// address is what a refused caller is told to use.
func (p hostPolicy) address(secure bool) string {
	if secure && p.tls.name != "" {
		return tailnetURL(strings.ToLower(p.tls.name), p.tls.tailnetPort)
	}
	return "http://localhost:" + p.port
}

func (s *Service) hostPolicy() hostPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, port, _ := net.SplitHostPort(s.addr)
	return hostPolicy{port: port, tls: s.tls}
}

// markSecure sets Secure from the request, so an http and an https listener each get the right flag.
func markSecure(c *http.Cookie, r *http.Request) { c.Secure = r.TLS != nil }

func refuseHost(w http.ResponseWriter, p hostPolicy, r *http.Request) {
	writeErr(w, http.StatusForbidden, "wrong host: use "+p.address(r.TLS != nil))
}
