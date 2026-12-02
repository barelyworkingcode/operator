// Package loopnet is a network of nodes on one machine. Each node lists itself in a shared registry
// folder and listens on 127.0.0.1; a connection opens with one envelope line naming the dialer, and the
// listener keeps it only if that name is registered. It has no encryption and no authentication beyond
// "the name is registered": anyone who can write the folder or reach 127.0.0.1 can claim any name.
package loopnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/peernet"
)

const (
	envelopeMax  = 128
	envelopeWait = 2 * time.Second
	magic        = "opnet1 "
)

// ErrExists is Up on a name whose node still runs.
var ErrExists = peernet.ErrExists

type record struct {
	Device string            `json:"device"`
	Addr   netip.Addr        `json:"addr"`
	Ports  map[string]uint16 `json:"ports"`
	PID    int               `json:"pid"`
	// Tags are the tags the node stated at join, as a tailnet device carries its key's tags.
	Tags []string `json:"tags,omitempty"`
	// ID is set by hand in a registry file, as a test seed; no node writes it.
	ID string `json:"id,omitempty"`
	// LastSeen is set by hand in a registry file, as a test seed; no node writes it.
	LastSeen *time.Time `json:"last_seen,omitempty"`
}

type loop struct {
	dir string

	mu     sync.Mutex
	self   *record
	device string // the last name this node held, for Forget after Close
}

func New(dir string) peernet.Network { return &loop{dir: dir} }

func (l *loop) path(device string) string { return filepath.Join(l.dir, device+".json") }

func (l *loop) records() []record {
	files, _ := filepath.Glob(filepath.Join(l.dir, "*.json"))
	var out []record
	for _, f := range files {
		var r record
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &r) == nil && r.Device != "" {
			out = append(out, r)
		}
	}
	return out
}

func (l *loop) Up(ctx context.Context, spec peernet.JoinSpec, _ func(string)) (peernet.Identity, error) {
	if spec.Hostname == "" {
		return peernet.Identity{}, errors.New("the loop network needs a device name")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.self != nil {
		return peernet.Identity{}, errors.New("the network is already up")
	}
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return peernet.Identity{}, err
	}
	used := map[netip.Addr]bool{}
	for _, r := range l.records() {
		if r.Device == spec.Hostname {
			if alive(r.PID) && r.PID != os.Getpid() {
				return peernet.Identity{}, ErrExists
			}
			continue
		}
		used[r.Addr] = true
	}
	base := netip.MustParseAddr("fd6f:7000::").As16()
	var addr netip.Addr
	for i := 1; ; i++ {
		b := base
		b[14], b[15] = byte(i>>8), byte(i)
		if a := netip.AddrFrom16(b); !used[a] {
			addr = a
			break
		}
	}
	rec := &record{Device: spec.Hostname, Addr: addr, Ports: map[string]uint16{}, PID: os.Getpid(), Tags: spec.Tags}
	if err := atomicfile.WriteJSON(l.path(rec.Device), rec, 0o644); err != nil {
		return peernet.Identity{}, err
	}
	l.self, l.device = rec, rec.Device
	return peernet.Identity{Device: rec.Device, Addr: rec.Addr, Tags: rec.Tags}, nil
}

// PlainName makes loopnet a peernet.Plain: its connections are loopback.
func (l *loop) PlainName() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.self == nil {
		return ""
	}
	return l.self.Device
}

func (l *loop) Listen(port uint16) (net.Listener, error) {
	l.mu.Lock()
	rec := l.self
	l.mu.Unlock()
	if rec == nil {
		return nil, errors.New("the network is not up")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	rec.Ports[strconv.Itoa(int(port))] = uint16(ln.Addr().(*net.TCPAddr).Port)
	err = atomicfile.WriteJSON(l.path(rec.Device), rec, 0o644)
	l.mu.Unlock()
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	pl := &listener{Listener: ln, l: l, conns: make(chan net.Conn), done: make(chan struct{})}
	go pl.run()
	return pl, nil
}

type listener struct {
	net.Listener
	l     *loop
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (p *listener) run() {
	for {
		c, err := p.Listener.Accept()
		if err != nil {
			p.once.Do(func() { close(p.done) })
			return
		}
		go p.admit(c)
	}
}

func (p *listener) admit(c net.Conn) {
	peer, ok := p.l.readEnvelope(c)
	if !ok {
		_ = c.Close()
		return
	}
	select {
	case p.conns <- &conn{Conn: c, remote: net.TCPAddrFromAddrPort(netip.AddrPortFrom(peer.Addr, 1))}:
	case <-p.done:
		_ = c.Close()
	}
}

func (p *listener) Accept() (net.Conn, error) {
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.done:
		return nil, net.ErrClosed
	}
}

func (p *listener) Close() error {
	p.once.Do(func() { close(p.done) })
	return p.Listener.Close()
}

type conn struct {
	net.Conn
	remote net.Addr
}

func (c *conn) RemoteAddr() net.Addr { return c.remote }

// readEnvelope reads byte by byte so nothing past the line is consumed.
func (l *loop) readEnvelope(c net.Conn) (record, bool) {
	_ = c.SetReadDeadline(time.Now().Add(envelopeWait))
	var line []byte
	one := make([]byte, 1)
	for len(line) < envelopeMax {
		if _, err := c.Read(one); err != nil {
			return record{}, false
		}
		if one[0] == '\n' {
			_ = c.SetReadDeadline(time.Time{})
			name, ok := strings.CutPrefix(string(line), magic)
			if !ok {
				return record{}, false
			}
			for _, r := range l.records() {
				if r.Device == name {
					return r, true
				}
			}
			return record{}, false
		}
		line = append(line, one[0])
	}
	return record{}, false
}

func (l *loop) Dial(ctx context.Context, addr netip.Addr, port uint16) (net.Conn, error) {
	l.mu.Lock()
	self := l.self
	l.mu.Unlock()
	if self == nil {
		return nil, errors.New("the network is not up")
	}
	for _, r := range l.records() {
		if r.Addr != addr {
			continue
		}
		p, ok := r.Ports[strconv.Itoa(int(port))]
		if !ok || !alive(r.PID) {
			break
		}
		var d net.Dialer
		c, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(p))))
		if err != nil {
			return nil, err
		}
		if _, err := c.Write([]byte(magic + self.Device + "\n")); err != nil {
			_ = c.Close()
			return nil, err
		}
		return c, nil
	}
	return nil, fmt.Errorf("no node at %s on this network", addr)
}

func (l *loop) WhoIs(_ context.Context, remoteAddr string) (peernet.Identity, error) {
	ap, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return peernet.Identity{}, err
	}
	for _, r := range l.records() {
		if r.Addr == ap.Addr() {
			return peernet.Identity{Device: r.Device, Addr: r.Addr, Tags: r.Tags}, nil
		}
	}
	return peernet.Identity{}, fmt.Errorf("no node at %s on this network", ap.Addr())
}

func (l *loop) Peers(context.Context) ([]peernet.Peer, error) {
	l.mu.Lock()
	self := l.self
	l.mu.Unlock()
	var out []peernet.Peer
	for _, r := range l.records() {
		if self != nil && r.Device == self.Device {
			continue
		}
		on := alive(r.PID)
		out = append(out, peernet.Peer{Identity: peernet.Identity{Device: r.Device, Addr: r.Addr, ID: r.ID, Tags: r.Tags}, Online: &on, LastSeen: r.LastSeen})
	}
	return out, nil
}

// Close marks the record offline, as a crash would, and keeps it so peers show the node offline.
func (l *loop) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	self := l.self
	l.self = nil
	if self == nil {
		return nil
	}
	self.PID = 0
	return atomicfile.WriteJSON(l.path(self.Device), self, 0o644)
}

// Forget removes the node's record: it has left the network for good.
func (l *loop) Forget() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.device == "" {
		return nil
	}
	if err := os.Remove(l.path(l.device)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
