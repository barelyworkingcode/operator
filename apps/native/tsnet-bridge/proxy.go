package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// DialFunc dials an upstream TCP target (typically tsnet.Server.Dial).
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// ConnectProxy is an authenticated loopback HTTP CONNECT proxy that forwards
// tunnels exclusively through the supplied DialFunc. Every launch generates
// fresh random 32-byte credentials so other local processes cannot borrow the
// app's tag:op-human tailnet reach.
type ConnectProxy struct {
	listener net.Listener
	server   *http.Server
	user     string
	pass     string
	dial     DialFunc
	// target, when set, is the one host:port a tunnel may reach; any other CONNECT is refused.
	target string

	closeOnce sync.Once
}

func randomCredentialHex() (string, error) {
	var b [32]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// NewConnectProxy starts a loopback HTTP CONNECT proxy on 127.0.0.1:0.
func NewConnectProxy(dial DialFunc) (*ConnectProxy, error) {
	return newConnectProxy(dial, "")
}

// NewTargetConnectProxy starts a loopback HTTP CONNECT proxy on 127.0.0.1:0 that tunnels only to target (host:port).
func NewTargetConnectProxy(dial DialFunc, target string) (*ConnectProxy, error) {
	host, port, err := net.SplitHostPort(target)
	if err != nil || host == "" || port == "" {
		return nil, fmt.Errorf("proxy target %q must be host:port", target)
	}
	return newConnectProxy(dial, net.JoinHostPort(strings.ToLower(host), port))
}

func newConnectProxy(dial DialFunc, target string) (*ConnectProxy, error) {
	if dial == nil {
		return nil, errors.New("dial function is required")
	}
	user, err := randomCredentialHex()
	if err != nil {
		return nil, fmt.Errorf("generate proxy username: %w", err)
	}
	pass, err := randomCredentialHex()
	if err != nil {
		return nil, fmt.Errorf("generate proxy password: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen on loopback: %w", err)
	}
	p := &ConnectProxy{
		listener: ln,
		user:     user,
		pass:     pass,
		dial:     dial,
		target:   target,
	}
	p.server = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() {
		_ = p.server.Serve(ln)
	}()
	return p, nil
}

func (p *ConnectProxy) Addr() string     { return p.listener.Addr().String() }
func (p *ConnectProxy) Username() string { return p.user }
func (p *ConnectProxy) Password() string { return p.pass }
func (p *ConnectProxy) Target() string   { return p.target }

func (p *ConnectProxy) Close() error {
	var err error
	p.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err = p.server.Shutdown(ctx)
		_ = p.listener.Close()
	})
	return err
}

func (p *ConnectProxy) authorized(r *http.Request) bool {
	hdr := r.Header.Get("Proxy-Authorization")
	if hdr == "" {
		return false
	}
	scheme, encoded, ok := strings.Cut(hdr, " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return false
	}
	user, pass, ok := strings.Cut(string(decoded), ":")
	if !ok {
		return false
	}
	userOK := subtle.ConstantTimeCompare([]byte(user), []byte(p.user)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(pass), []byte(p.pass)) == 1
	return userOK && passOK
}

func (p *ConnectProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.authorized(r) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="operator-tsnet"`)
		http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
		return
	}
	if r.Method != http.MethodConnect {
		http.Error(w, "only HTTP CONNECT is supported", http.StatusMethodNotAllowed)
		return
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || host == "" || port == "" {
		http.Error(w, "CONNECT target must be host:port", http.StatusBadRequest)
		return
	}
	if p.target != "" && net.JoinHostPort(strings.ToLower(host), port) != p.target {
		http.Error(w, "this proxy tunnels only to "+p.target, http.StatusForbidden)
		return
	}

	dialCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	upstream, err := p.dial(dialCtx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		http.Error(w, fmt.Sprintf("dial %s: %v", r.Host, err), http.StatusBadGateway)
		return
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	clientConn, clientBuf, err := hj.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}

	if _, err := clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		_ = clientConn.Close()
		_ = upstream.Close()
		return
	}

	// Flush any bytes already buffered by http.Server before piping raw TCP.
	var clientReader io.Reader = clientConn
	if clientBuf != nil && clientBuf.Reader.Buffered() > 0 {
		clientReader = io.MultiReader(clientBuf.Reader, clientConn)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, clientReader)
		closeWrite(upstream)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(clientConn, upstream)
		closeWrite(clientConn)
	}()
	wg.Wait()
	_ = upstream.Close()
	_ = clientConn.Close()
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}
