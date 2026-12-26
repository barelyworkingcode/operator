package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
	"tailscale.com/types/views"
)

func TestValidateHostname(t *testing.T) {
	valid := []string{
		"human-mac",
		"human-iphone",
		"human-ipad-pro-2",
		"human-a",
		"human-1",
		"human-" + strings.Repeat("a", 57), // 6 + 57 = 63
	}
	for _, h := range valid {
		if err := ValidateHostname(h); err != nil {
			t.Errorf("ValidateHostname(%q) unexpected error: %v", h, err)
		}
	}

	invalid := []string{
		"",
		"op",
		"op-chief",
		"op-mac",
		"OP-chief",
		"op-human",
		"iphone",
		"macbook",
		"human-",
		"human--mac",
		"human-mac-",
		"human-Mac",
		"human-mac_1",
		"human-mac.local",
		" human-mac",
		"human-mac ",
		"human-" + strings.Repeat("a", 58), // 64 > 63
	}
	for _, h := range invalid {
		if err := ValidateHostname(h); err == nil {
			t.Errorf("ValidateHostname(%q) expected error, got nil", h)
		}
	}
}

func TestStartRejectsInvalidHostnameBeforeCreatingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "should-not-exist")
	if _, err := startInstance("op-chief", dir, "", ""); err == nil {
		t.Fatal("expected op-chief to be rejected")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected state dir not to be created on rejected hostname, stat err=%v", err)
	}
	if _, err := startInstance("my-mac", dir, "", ""); err == nil {
		t.Fatal("expected non-human hostname to be rejected")
	}
}

func TestUnknownHandleStatus(t *testing.T) {
	st := getStatus(999999)
	if st.State != "stopped" {
		t.Fatalf("expected state=stopped, got %q", st.State)
	}
	if st.Error == "" {
		t.Fatal("expected non-empty error for unknown handle")
	}
}

func TestInteractiveLoginSurfacesAuthURLUntilRunning(t *testing.T) {
	inst := &instance{status: Status{State: "starting"}}
	needsLogin := ipn.NeedsLogin
	loginURL := "https://login.tailscale.com/a/abc123"

	if inst.applyNotify(ipn.Notify{State: &needsLogin}) {
		t.Fatal("NeedsLogin must not report running")
	}
	st := inst.snapshot()
	if st.State != "needs_login" || st.Error != "" {
		t.Fatalf("after NeedsLogin: state=%q error=%q, want needs_login with no error", st.State, st.Error)
	}

	inst.applyNotify(ipn.Notify{BrowseToURL: &loginURL})
	st = inst.snapshot()
	if st.State != "needs_login" || st.AuthURL != loginURL {
		t.Fatalf("after BrowseToURL: state=%q auth_url=%q", st.State, st.AuthURL)
	}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"state":"needs_login"`) || !strings.Contains(string(b), `"auth_url":"`+loginURL+`"`) {
		t.Fatalf("status JSON missing needs_login/auth_url: %s", b)
	}

	running := ipn.Running
	if !inst.applyNotify(ipn.Notify{State: &running}) {
		t.Fatal("Running must report running")
	}
	inst.applyIPNStatus(&ipnstate.Status{}, "running")
	st = inst.snapshot()
	if st.State != "running" || st.AuthURL != "" {
		t.Fatalf("after Running: state=%q auth_url=%q, want running with auth_url cleared", st.State, st.AuthURL)
	}
}

func TestRebindAndStopWhileAwaitingLogin(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	controlURL := "http://" + ln.Addr().String()
	ln.Close()

	handle, err := startInstance("human-test", t.TempDir(), "", controlURL)
	if err != nil {
		t.Fatalf("start with empty auth key: %v", err)
	}
	registryMu.Lock()
	inst := registry[handle]
	registryMu.Unlock()
	deadline := time.Now().Add(30 * time.Second)
	for {
		st := getStatus(handle)
		if st.State == "needs_login" {
			if st.Error != "" {
				t.Fatalf("needs_login carries error %q, want none", st.Error)
			}
			break
		}
		if st.State == "error" {
			t.Fatalf("start with empty auth key reported error: %q", st.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("never reached needs_login, last state=%q", st.State)
		}
		time.Sleep(20 * time.Millisecond)
	}

	if err := rebindInstance(handle); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	if st := getStatus(handle); st.State != "needs_login" {
		t.Fatalf("after rebind: state=%q, want needs_login", st.State)
	}

	done := make(chan error, 1)
	go func() { done <- stopInstance(handle) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("stop did not return while awaiting login")
	}
	if st := inst.snapshot(); st.State != "stopped" {
		t.Fatalf("after stop: state=%q, want stopped", st.State)
	}
}

func TestConnectProxyRejectsUnauthenticated(t *testing.T) {
	var dialed atomic.Int32
	proxy, err := NewConnectProxy(func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed.Add(1)
		return nil, errors.New("should not dial")
	})
	if err != nil {
		t.Fatalf("NewConnectProxy: %v", err)
	}
	defer proxy.Close()

	if len(proxy.Username()) != 64 || len(proxy.Password()) != 64 {
		t.Fatalf("expected 64-hex-char (32-byte) credentials, got len(user)=%d len(pass)=%d", len(proxy.Username()), len(proxy.Password()))
	}

	cases := []struct {
		name string
		hdr  string
	}{
		{"missing header", ""},
		{"wrong scheme", "Bearer " + proxy.Username()},
		{"bad base64", "Basic !!!not-base64!!!"},
		{"no colon", "Basic " + base64.StdEncoding.EncodeToString([]byte("nocolon"))},
		{"wrong password", "Basic " + base64.StdEncoding.EncodeToString([]byte(proxy.Username()+":wrong"))},
		{"wrong username", "Basic " + base64.StdEncoding.EncodeToString([]byte("wrong:"+proxy.Password()))},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := net.DialTimeout("tcp", proxy.Addr(), 2*time.Second)
			if err != nil {
				t.Fatalf("dial proxy: %v", err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

			req := "CONNECT example.ts.net:8443 HTTP/1.1\r\nHost: example.ts.net:8443\r\n"
			if tc.hdr != "" {
				req += "Proxy-Authorization: " + tc.hdr + "\r\n"
			}
			req += "\r\n"
			if _, err := io.WriteString(conn, req); err != nil {
				t.Fatalf("write request: %v", err)
			}

			resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
			if err != nil {
				t.Fatalf("read response: %v", err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusProxyAuthRequired {
				t.Fatalf("expected 407, got %d", resp.StatusCode)
			}
			if !strings.Contains(resp.Header.Get("Proxy-Authenticate"), "Basic") {
				t.Fatalf("expected Proxy-Authenticate Basic header, got %q", resp.Header.Get("Proxy-Authenticate"))
			}
		})
	}

	if got := dialed.Load(); got != 0 {
		t.Fatalf("unauthenticated requests must never dial upstream, dialed=%d", got)
	}
}

func TestConnectProxyTunnelForwarding(t *testing.T) {
	// Start a local echo server to simulate a tailnet target.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	var dialedTarget string
	proxy, err := NewConnectProxy(func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialedTarget = addr
		var d net.Dialer
		return d.DialContext(ctx, network, echoLn.Addr().String())
	})
	if err != nil {
		t.Fatalf("NewConnectProxy: %v", err)
	}
	defer proxy.Close()

	conn, err := net.DialTimeout("tcp", proxy.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	creds := base64.StdEncoding.EncodeToString([]byte(proxy.Username() + ":" + proxy.Password()))
	req := fmt.Sprintf("CONNECT op-chief.example.ts.net:8443 HTTP/1.1\r\nHost: op-chief.example.ts.net:8443\r\nProxy-Authorization: Basic %s\r\n\r\n", creds)
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatalf("write CONNECT: %v", err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read CONNECT response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 Connection Established, got %d", resp.StatusCode)
	}
	if dialedTarget != "op-chief.example.ts.net:8443" {
		t.Fatalf("expected proxy to dial op-chief.example.ts.net:8443, got %q", dialedTarget)
	}

	payload := "hello through embedded tsnet connect tunnel\n"
	if _, err := io.WriteString(conn, payload); err != nil {
		t.Fatalf("write through tunnel: %v", err)
	}
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read from tunnel: %v", err)
	}
	if line != payload {
		t.Fatalf("echo mismatch: got %q, want %q", line, payload)
	}
}

func TestConnectProxyRejectsNonConnectWhenAuthenticated(t *testing.T) {
	proxy, err := NewConnectProxy(func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, errors.New("should not dial")
	})
	if err != nil {
		t.Fatalf("NewConnectProxy: %v", err)
	}
	defer proxy.Close()

	conn, err := net.DialTimeout("tcp", proxy.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	creds := base64.StdEncoding.EncodeToString([]byte(proxy.Username() + ":" + proxy.Password()))
	req := fmt.Sprintf("GET http://op-chief.example.ts.net:8443/ HTTP/1.1\r\nHost: op-chief.example.ts.net:8443\r\nProxy-Authorization: Basic %s\r\n\r\n", creds)
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatalf("write GET: %v", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("read GET response: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", resp.StatusCode)
	}
}

func TestDiscoverChiefPrefersOnlineTaggedPeer(t *testing.T) {
	chiefTags := views.SliceOf([]string{"tag:op-chief"})
	peers := []*ipnstate.PeerStatus{
		{HostName: "op-chief", DNSName: "op-chief.example.ts.net.", Online: true},
		{HostName: "chief-b", DNSName: "chief-b.example.ts.net.", Tags: &chiefTags, Online: false},
		{HostName: "chief-a", DNSName: "chief-a.example.ts.net.", Tags: &chiefTags, Online: true},
		{HostName: "chief-c", DNSName: "chief-c.example.ts.net.", Tags: &chiefTags, Online: true},
		{HostName: "human-phone", DNSName: "human-phone.example.ts.net.", Online: true},
	}
	st := &ipnstate.Status{Peer: map[key.NodePublic]*ipnstate.PeerStatus{}}
	for _, p := range peers {
		st.Peer[key.NewNode().Public()] = p
	}

	inst := &instance{status: Status{State: "starting"}}
	inst.applyIPNStatus(st, "running")
	b, err := json.Marshal(inst.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	want := `"discovered_chief_url":"https://chief-a.example.ts.net:8443/"`
	if !strings.Contains(string(b), want) {
		t.Fatalf("status JSON %s missing %s", b, want)
	}
}

func TestDiscoverChiefFallsBackToHostname(t *testing.T) {
	st := &ipnstate.Status{Peer: map[key.NodePublic]*ipnstate.PeerStatus{
		key.NewNode().Public(): {HostName: "laptop", DNSName: "laptop.example.ts.net.", Online: true},
		key.NewNode().Public(): {HostName: "OP-Chief", DNSName: "op-chief-1.example.ts.net.", Online: true},
	}}
	if got, want := discoverChiefURL(st), "https://op-chief-1.example.ts.net:8443/"; got != want {
		t.Fatalf("discoverChiefURL = %q, want %q", got, want)
	}
}
