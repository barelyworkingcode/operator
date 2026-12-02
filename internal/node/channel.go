package node

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The channel is how op reaches a node inside a VM whose engine has no exec (krun). The engine
// publishes one guest port on the host's loopback; this listener accepts there.
//
// Wire shape: the client's first line is "<token>". A right token gets "ok <next>\n", where next
// is the token the following connection must present; the rest is the same byte stream `op node pipe`
// carries. A wrong token gets the connection closed with nothing written.
// A token is honoured once: a second connection with a used token is refused.
const (
	// ChannelPortEnv holds the guest port the channel listens on; unset, the node opens no channel.
	ChannelPortEnv = "OP_CHANNEL_PORT"
	// ChannelVsockPortEnv holds the AF_VSOCK port the channel listens on in a Cloud Hypervisor VM (Linux only);
	// the host reaches it through the VMM's vsock socket. It is used when ChannelPortEnv is unset.
	ChannelVsockPortEnv = "OP_CHANNEL_VSOCK_PORT"
	// ChannelTokenFileEnv names the file that holds the first token. The engine mounts it as a secret
	// (op vm-init writes it from the VM's seed), so the value is never on a command line or in the environment.
	ChannelTokenFileEnv = "OP_CHANNEL_TOKEN_FILE"

	channelLineMax    = 256
	channelAuthWindow = 5 * time.Second
)

type channelAuth struct {
	mu    sync.Mutex
	token string
}

// valid reports whether presented is the current token, without spending it.
func (a *channelAuth) valid(presented string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return subtle.ConstantTimeCompare([]byte(presented), []byte(a.token)) == 1
}

// take reports whether presented is the current token, and if so replaces it with a fresh one.
// A wrong token leaves the current one in place; of two connections with the right one, one wins.
func (a *channelAuth) take(presented string) (next string, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if subtle.ConstantTimeCompare([]byte(presented), []byte(a.token)) != 1 {
		return "", false
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", false
	}
	a.token = hex.EncodeToString(b[:])
	return a.token, true
}

// channelConn is one channel connection: a TCP one, or an AF_VSOCK one the net package cannot wrap.
type channelConn interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
}

// channelListener is where channel connections arrive.
type channelListener interface {
	accept() (channelConn, error)
	Close() error
}

type tcpChannel struct{ net.Listener }

func (l tcpChannel) accept() (channelConn, error) { return l.Accept() }

// startChannel opens the channel when the environment asks for one: on TCP with ChannelPortEnv, else on
// AF_VSOCK with ChannelVsockPortEnv. It returns a stop function.
func startChannel(ctx context.Context, stateDir string) (func(), error) {
	port, vsock := os.Getenv(ChannelPortEnv), ""
	if port == "" {
		vsock = os.Getenv(ChannelVsockPortEnv)
		if vsock == "" {
			return func() {}, nil
		}
	}
	tok, err := channelToken()
	if err != nil {
		return nil, err
	}
	var ln channelListener
	if vsock != "" {
		p, perr := strconv.ParseUint(vsock, 10, 32)
		if perr != nil || p == 0 || p == 0xFFFFFFFF {
			return nil, fmt.Errorf("%s %q is not a vsock port", ChannelVsockPortEnv, vsock)
		}
		ln, err = listenVsock(uint32(p))
	} else {
		// All interfaces inside the guest: the engine publishes the port on the host's 127.0.0.1 only.
		var tl net.Listener
		tl, err = net.Listen("tcp", ":"+port)
		ln = tcpChannel{tl}
	}
	if err != nil {
		return nil, fmt.Errorf("listen for the channel: %w", err)
	}
	auth := &channelAuth{token: tok}
	go func() {
		for {
			c, err := ln.accept()
			if err != nil {
				return
			}
			go serveChannel(ctx, stateDir, auth, c)
		}
	}()
	return func() { ln.Close() }, nil
}

// channelToken reads the first token from the file ChannelTokenFileEnv names.
func channelToken() (string, error) {
	file := os.Getenv(ChannelTokenFileEnv)
	if file == "" {
		return "", fmt.Errorf("a channel port is set but %s is not", ChannelTokenFileEnv)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("read the channel token: %w", err)
	}
	tok := strings.TrimSpace(string(raw))
	if len(tok) < 32 {
		return "", fmt.Errorf("the channel token in %s is shorter than 32 bytes", file)
	}
	return tok, nil
}

// readTokenLine reads the first line without buffering past it, so the frames that follow stay in c.
func readTokenLine(c channelConn) (string, error) {
	_ = c.SetReadDeadline(time.Now().Add(channelAuthWindow))
	defer c.SetReadDeadline(time.Time{})
	var sb strings.Builder
	one := make([]byte, 1)
	for sb.Len() <= channelLineMax {
		if _, err := io.ReadFull(c, one); err != nil {
			return "", err
		}
		if one[0] == '\n' {
			return sb.String(), nil
		}
		sb.WriteByte(one[0])
	}
	return "", errors.New("token line too long")
}

func serveChannel(ctx context.Context, stateDir string, auth *channelAuth, c channelConn) {
	defer c.Close()
	line, err := readTokenLine(c)
	if err != nil {
		return
	}
	presented, _, _ := strings.Cut(line, " ") // an older client sends a mode after the token; it is ignored
	// A wrong token costs the node nothing: no dial for it.
	if !auth.valid(presented) {
		return
	}
	// Reach the node before the token is spent, so a failed dial costs the caller no token.
	node, err := Dial(ctx, stateDir)
	if err != nil {
		return
	}
	defer node.Close()
	next, ok := auth.take(presented)
	if !ok {
		return
	}
	w := bufio.NewWriter(c)
	fmt.Fprintf(w, "ok %s\n", next)
	if w.Flush() != nil {
		return
	}
	go func() { _, _ = io.Copy(node, c); _ = node.CloseWrite() }()
	// The node ends the connection after the client's stdin ends, so its end is the end of the channel.
	_, _ = io.Copy(c, node)
}
