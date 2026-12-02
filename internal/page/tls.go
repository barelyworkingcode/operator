package page

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/peernet"
)

const (
	tlsOff       = "off"
	tlsPending   = "pending"
	tlsListening = "listening"
	tlsRefused   = "refused"

	certRefresh = 24 * time.Hour
	prewarmWait = 2 * time.Minute
)

// TLSProvider is the tailnet side of HTTPS; the mesh service satisfies it, so this package never imports tsnet.
type TLSProvider interface {
	Name() (string, error)
	Config() (*tls.Config, error)
	Listen(port uint16) (net.Listener, error)
	Prewarm(ctx context.Context) error
	OnReady(func()) // called each time the tailnet comes up
}

type TLSStatus struct {
	State string   `json:"state"` // off|pending|listening|refused
	Name  string   `json:"name,omitempty"`
	Error string   `json:"error,omitempty"`
	Hint  string   `json:"hint,omitempty"`
	URLs  []string `json:"urls,omitempty"`

	Listen      []string `json:"listen,omitempty"`       // the HTTPS interfaces bound: "127.0.0.1:8443", "0.0.0.0:8443", "tailnet:8443"
	ListenError string   `json:"listen_error,omitempty"` // why tls_listen "all" did not bind; the loopback listener answers
}

// tlsRun is what the HTTPS side has bound. Guarded by Service.mu.
type tlsRun struct {
	status      TLSStatus
	loopback    net.Listener       // 127.0.0.1:<tls_port>, or 0.0.0.0:<tls_port> when tls_listen is "all", which covers loopback
	bound       string             // the address loopback is on
	allErr      string             // why tls_listen "all" fell back to loopback only
	tailnet     net.Listener       // cleared when the tailnet goes down, so the next OnReady binds again
	stopRefresh context.CancelFunc // nil: no refresher runs
	warmed      chan struct{}      // closed when the first certificate fetch ends, win or lose; nil until the listeners bind
}

// warmListener holds back Accept until the first certificate fetch ends. The first issue takes about half a
// minute, and net/http ends a handshake after ReadHeaderTimeout (10 seconds) of waiting for the certificate,
// which a client sees as EOF. A connection that waits in the backlog starts its handshake clock at Accept.
type warmListener struct {
	net.Listener
	warmed <-chan struct{}
	done   chan struct{}
	once   sync.Once
}

func (l *warmListener) Accept() (net.Conn, error) {
	select {
	case <-l.warmed:
	case <-l.done:
		return nil, net.ErrClosed
	}
	return l.Listener.Accept()
}

func (l *warmListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Listener.Close()
}

func (s *Service) releaseWarmed() {
	if w := s.tlsRun.warmed; w != nil {
		select {
		case <-w:
		default:
			close(w)
		}
	}
}

func (s *Service) warmListen(ln net.Listener) net.Listener {
	return &warmListener{Listener: ln, warmed: s.tlsRun.warmed, done: make(chan struct{})}
}

// tlsReady is the OnReady callback. It asks the provider for the name before it takes the mutex.
func (s *Service) tlsReady() {
	s.mu.Lock()
	on := s.running && s.ctx.Err() == nil && s.cfg.TLS == TLSTailnet
	s.mu.Unlock()
	name, err := s.lookupName(on)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running && s.ctx.Err() == nil {
		s.bindTLS(name, err)
	}
}

// lookupName reads the tailnet name from the provider; Name can wait on the node, so no caller holds s.mu.
func (s *Service) lookupName(on bool) (string, error) {
	if !on || s.opts.TLS == nil {
		return "", nil
	}
	return s.opts.TLS.Name()
}

// bindTLS brings the HTTPS listeners up when page.json asks for them and the tailnet allows it, and
// records the outcome. It never touches the HTTP listener. Caller holds s.mu; name and err come from lookupName.
func (s *Service) bindTLS(name string, err error) {
	s.bindTLSOnce(name, err)
	// A listener bound earlier keeps answering when the tailnet later drops or refuses, so the status still
	// names it: an open setting must stay visible.
	if st := &s.tlsRun.status; st.State != tlsListening && st.State != tlsOff && s.tlsRun.loopback != nil {
		st.Listen, st.ListenError = []string{s.tlsRun.bound}, s.tlsRun.allErr
		s.logMsg("warn", "page.tls", "the page still serves HTTPS on "+s.tlsRun.bound+" while the tailnet side is "+st.State)
	}
}

func (s *Service) bindTLSOnce(name string, err error) {
	p := s.opts.TLS
	if s.cfg.TLS != TLSTailnet || p == nil {
		s.tlsRun.status = TLSStatus{State: tlsOff}
		return
	}
	if errors.Is(err, peernet.ErrJoining) {
		s.tlsRun.status = TLSStatus{State: tlsPending}
		return
	}
	if err != nil {
		s.tlsRun.status = refusal(err)
		return
	}
	tlsPort, tailnetPort := s.cfg.tlsPort(), s.cfg.tailnetPort()
	s.tls = tlsHosts{name: name, tlsPort: tlsPort, tailnetPort: tailnetPort}
	st := TLSStatus{State: tlsRefused, Name: name}
	if err := s.serveTLS(p, tlsPort, tailnetPort); err != nil {
		// No refresher will start, so nothing else would release a loopback listener that is already waiting.
		s.releaseWarmed()
		st.Error, st.Hint = err.Error(), "free the port, or set tls_port and tls_tailnet_port in ~/.op/page.json"
		s.tlsRun.status = st
		return
	}
	st.State = tlsListening
	host := "https://" + name
	if tailnetPort != 443 {
		host += ":" + strconv.Itoa(tailnetPort)
	}
	st.URLs = []string{host}
	if own := "https://" + name + ":" + strconv.Itoa(tlsPort); own != host {
		st.URLs = append(st.URLs, own)
	}
	st.Listen = []string{s.tlsRun.bound, "tailnet:" + strconv.Itoa(tailnetPort)}
	st.ListenError = s.tlsRun.allErr
	note := "the page serves HTTPS on " + strings.Join(st.Listen, " and ")
	if s.cfg.TLSListen == TLSListenAll && s.tlsRun.allErr == "" {
		note += "; tls_listen is all, so any device on the network reaches the sign-in page"
	}
	s.logMsg("info", "page.tls", note)
	s.tlsRun.status = st
	if s.tlsRun.stopRefresh == nil {
		rctx, cancel := context.WithCancel(s.ctx)
		s.tlsRun.stopRefresh = cancel
		s.wg.Add(1)
		go s.refreshCert(rctx, p, s.tlsRun.warmed)
	}
}

func refusal(err error) TLSStatus {
	st := TLSStatus{State: tlsRefused, Error: err.Error(), Hint: "see the node log, op: page.tls"}
	switch {
	case errors.Is(err, peernet.ErrNoTailnet):
		st.Hint = "run: op setup"
	case errors.Is(err, peernet.ErrNoMagicDNS):
		st.Hint = "turn on MagicDNS on the DNS page of the tailnet console"
	case errors.Is(err, peernet.ErrNoHTTPS):
		st.Hint = "turn on HTTPS Certificates on the DNS page of the tailnet console; the node and tailnet names go into a public log"
	}
	return st
}

// serveTLS binds the loopback and tailnet HTTPS listeners that are not up yet, behind the one http.Server.
func (s *Service) serveTLS(p TLSProvider, tlsPort, tailnetPort int) error {
	conf := providerConfig(p)
	if s.tlsRun.warmed == nil {
		s.tlsRun.warmed = make(chan struct{})
	}
	if s.tlsRun.loopback == nil {
		var ln net.Listener
		if s.cfg.TLSListen == TLSListenAll {
			// One bind on 0.0.0.0 covers loopback; a second on 127.0.0.1 would collide on the same port.
			all := "0.0.0.0:" + strconv.Itoa(tlsPort)
			var err error
			if ln, err = net.Listen("tcp4", all); err != nil {
				s.tlsRun.allErr = fmt.Sprintf("listen on %s: %v; the page answers on 127.0.0.1:%d only", all, err, tlsPort)
				s.log("warn", "page.tls", errors.New(s.tlsRun.allErr))
				ln = nil
			} else {
				s.tlsRun.allErr = ""
			}
		}
		if ln == nil {
			var err error
			if ln, err = net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(tlsPort)); err != nil {
				return fmt.Errorf("listen on 127.0.0.1:%d: %w", tlsPort, err)
			}
		}
		s.tlsRun.loopback, s.tlsRun.bound = ln, ln.Addr().String()
		s.tlsUp.Store(true)
		s.serve(s.http, tls.NewListener(s.warmListen(ln), conf))
	}
	if s.tlsRun.tailnet == nil {
		ln, err := p.Listen(uint16(tailnetPort))
		if err != nil {
			return fmt.Errorf("listen on the tailnet port %d: %w", tailnetPort, err)
		}
		s.tlsRun.tailnet = ln
		hs := s.http
		wl := s.warmListen(ln)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			err := hs.Serve(tls.NewListener(tailnetMarker{wl}, conf))
			s.mu.Lock()
			if s.tlsRun.tailnet == ln {
				s.tlsRun.tailnet = nil
			}
			s.mu.Unlock()
			if err != nil && !errors.Is(err, http.ErrServerClosed) && s.ctx.Err() == nil {
				s.log("warn", "page.tls", fmt.Errorf("the tailnet listener closed: %w", err))
			}
		}()
	}
	return nil
}

// providerConfig asks the provider on every handshake: after a Suspend and Resume the node builds a new
// tailnet, and a config taken once would keep the closed one's certificate source.
func providerConfig(p TLSProvider) *tls.Config {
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

// refreshCert fetches the certificate now and every 24 hours until the service closes, so a node that
// gets no handshake for weeks still renews. It logs each result as page.tls.
func (s *Service) refreshCert(ctx context.Context, p TLSProvider, warmed chan struct{}) {
	defer s.wg.Done()
	after := s.opts.After
	if after == nil {
		after = time.After
	}
	for {
		pctx, cancel := context.WithTimeout(ctx, prewarmWait)
		err := p.Prewarm(pctx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		level := "info"
		if err != nil {
			level = "warn"
		}
		s.log(level, "page.tls", err)
		select {
		case <-warmed:
		default:
			close(warmed)
		}
		select {
		case <-after(certRefresh):
		case <-ctx.Done():
			return
		}
	}
}
