package node

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/internal/vminit"
)

// The host reaches the node through a VMM's vsock socket: CONNECT, then the token; each channel hands back
// the token the next one presents.
func TestVsockChannelOK(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	state := t.TempDir()
	sock, err := SocketPath(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	node, err := net.Listen("unix", sock) // the node: it echoes
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	go acceptEach(node, func(c net.Conn) { _, _ = io.Copy(c, c); c.Close() })
	vmm, err := net.Listen("unix", filepath.Join(state, "vsock.sock")) // the VMM: CONNECT, then the guest's channel
	if err != nil {
		t.Fatal(err)
	}
	defer vmm.Close()
	token := strings.Repeat("t", 64)
	auth := &channelAuth{token: token}
	go acceptEach(vmm, func(c net.Conn) {
		if line, err := readTokenLine(c); err != nil || line != "CONNECT 1024" {
			c.Close()
			return
		}
		_, _ = io.WriteString(c, "OK 1\n")
		serveChannel(ctx, state, auth, c)
	})
	for i := 0; i < 2; i++ {
		conn, next, err := vminit.DialChannel(ctx, vmm.Addr().String(), 1024, token)
		if err != nil {
			t.Fatalf("channel %d: %v", i, err)
		}
		if _, err := io.WriteString(conn, "ping\n"); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, 5)
		if _, err := io.ReadFull(conn, got); err != nil || string(got) != "ping\n" {
			t.Fatalf("channel %d echoed %q: %v", i, got, err)
		}
		conn.Close()
		if next == token {
			t.Fatalf("channel %d handed back the token it spent", i)
		}
		token = next
	}
}

func acceptEach(ln net.Listener, serve func(net.Conn)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go serve(c)
	}
}
