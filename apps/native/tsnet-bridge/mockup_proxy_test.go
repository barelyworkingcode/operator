package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTargetConnectProxyTunnelsToItsTarget(t *testing.T) {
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

	dialed := make(chan string, 1)
	proxy, err := NewTargetConnectProxy(func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed <- addr
		var d net.Dialer
		return d.DialContext(ctx, network, echoLn.Addr().String())
	}, "OP-Chief.example.ts.net:8443")
	if err != nil {
		t.Fatalf("NewTargetConnectProxy: %v", err)
	}
	defer proxy.Close()
	if !strings.HasPrefix(proxy.Addr(), "127.0.0.1:") {
		t.Fatalf("proxy listens on %q, want loopback", proxy.Addr())
	}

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
		t.Fatalf("CONNECT status %d, want 200", resp.StatusCode)
	}
	if got := <-dialed; got != "op-chief.example.ts.net:8443" {
		t.Fatalf("dialed %q, want op-chief.example.ts.net:8443", got)
	}

	payload := "mockup bytes through the chief tunnel\n"
	if _, err := io.WriteString(conn, payload); err != nil {
		t.Fatalf("write through tunnel: %v", err)
	}
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read from tunnel: %v", err)
	}
	if line != payload {
		t.Fatalf("echo %q, want %q", line, payload)
	}
}
