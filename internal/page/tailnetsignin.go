package page

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
)

const (
	whoIsWait = 5 * time.Second
)

// TailnetIdentity is the identity source the page finds by type assertion on Options.TLS.
type TailnetIdentity interface {
	WhoIs(ctx context.Context, remoteAddr string) (peernet.Identity, error)
	OwnerLogin() string
}

type TailnetSignInStatus struct {
	Mode    string   `json:"mode"`
	Devices []string `json:"devices"`
	Active  bool     `json:"active"`         // the tailnet listener is bound and the identity source is present
	Note    string   `json:"note,omitempty"` // e.g. "owner login not set: run op setup --owner-login <login>; only a listed tag:op-human device is admitted"
}

// tailnetStatus is nil when the mode is off. Caller holds s.mu.
func (s *Service) tailnetStatus() *TailnetSignInStatus {
	if s.cfg.TailnetSignIn == "" {
		return nil
	}
	st := &TailnetSignInStatus{Mode: s.cfg.TailnetSignIn, Devices: slices.Clone(s.cfg.TailnetSignInDevices)}
	src, ok := s.opts.TLS.(TailnetIdentity)
	st.Active = ok && s.tlsRun.tailnet != nil
	switch {
	case !ok:
		st.Note = "the tailnet provider offers no identity: no device is admitted"
	case src.OwnerLogin() == "":
		st.Note = "owner login not set: run op setup --owner-login <login>; only a listed " + protocol.TagHuman + " device is admitted"
	}
	return st
}

// The listener under tls.NewListener marks each accepted connection, and ConnContext turns the mark into a
// context flag. Only the tailnet listener wraps, so no other listener's request carries the flag.
type tailnetCtxKey struct{}

type tailnetConn struct{ net.Conn }

type tailnetMarker struct{ net.Listener }

func (l tailnetMarker) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return tailnetConn{c}, nil
}

func tailnetConnContext(ctx context.Context, c net.Conn) context.Context {
	if tc, ok := c.(*tls.Conn); ok {
		if _, marked := tc.NetConn().(tailnetConn); marked {
			return context.WithValue(ctx, tailnetCtxKey{}, true)
		}
	}
	return ctx
}

// tailnetGate is the mode that applies to r: "" unless the request came in on the tailnet listener.
func (s *Service) tailnetGate(r *http.Request) (mode string, devices []string) {
	if on, _ := r.Context().Value(tailnetCtxKey{}).(bool); !on {
		return "", nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.TailnetSignIn, s.cfg.TailnetSignInDevices
}

// tailnetWho asks the tailnet who sent r and applies the policy. Any error refuses. Nothing is kept.
func (s *Service) tailnetWho(r *http.Request, mode string, devices []string) (peer authz.TailnetPeer, ok bool, reason string) {
	src, has := s.opts.TLS.(TailnetIdentity)
	if !has {
		return peer, false, "no identity source"
	}
	ctx, cancel := context.WithTimeout(r.Context(), whoIsWait)
	defer cancel()
	id, err := src.WhoIs(ctx, r.RemoteAddr)
	if err != nil {
		return peer, false, "identity lookup failed: " + err.Error()
	}
	peer = authz.TailnetPeer{Device: id.Device, Login: id.Login, Tags: id.Tags, Shared: id.Shared}
	ok, reason = authz.TailnetAdmit(authz.TailnetPolicy{Mode: mode, Devices: devices, OwnerLogin: src.OwnerLogin()}, peer)
	return peer, ok, reason
}

// logTailnet writes one page.signin.tailnet line. The path and query are never part of it.
func (s *Service) logTailnet(mode string, peer authz.TailnetPeer, role, refusal string) {
	e := telemetry.Entry{Time: time.Now(), Level: "info", Op: "page.signin.tailnet", Status: "ok", Trace: telemetry.NewTrace()}
	if refusal != "" {
		e.Level, e.Status, e.Error = "warn", "error", refusal
		e.Msg = mode + " refused device=" + peer.Device
	} else {
		e.Msg = mode + " admitted device=" + peer.Device + " login=" + peer.Login + " role=" + role
	}
	_ = s.opts.Logger.Log(e)
}

func loggedPath(r *http.Request) bool { return r.URL.Path == "/" || r.URL.Path == "/ws" }

// tailnetRequire is the check of mode require: the device must be listed before any sign-in route answers.
// It writes the refusal and reports false when the device may not use the page.
func (s *Service) tailnetRequire(w http.ResponseWriter, r *http.Request, devices []string) bool {
	peer, ok, reason := s.tailnetWho(r, authz.TailnetRequire, devices)
	if !ok {
		s.logTailnet(authz.TailnetRequire, peer, "", reason)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "this device may not use the page"})
		return false
	}
	if loggedPath(r) {
		s.logTailnet(authz.TailnetRequire, peer, "full", "")
	}
	return true
}
