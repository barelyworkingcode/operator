package mesh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/transport"
)

const peerTimeout = 5 * time.Second

type ForwardParams struct {
	Host string `json:"host"`
}

// forward carries the inner protocol of a local caller to the node named Host. The caller's
// session and role, and this node's name, replace what each inner hello says, so the caller
// cannot raise its role on the other node.
func (s *Service) forward(ctx context.Context, req serve.Request, b *serve.Bytes) (any, error) {
	var p ForwardParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Host == "" {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `forward params are {"host": "<name>"}`, Hint: "see docs/PROTOCOL.md"}
	}
	relay := req.Caller.Carrier == protocol.CarrierTailnet
	if relay && !req.Caller.OwnerRelay {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "forward serves the callers of this machine and the owner's relay, not the tailnet"}
	}
	s.mu.Lock()
	tn, self, leadTopic, topicOf, pinned := s.tailnet, s.cfg.Name, s.leadTopic, s.topicOf, s.pinned
	s.mu.Unlock()
	if tn == nil {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "this node is not on the tailnet", Hint: "run: op node join"}
	}
	peer, err := resolvePeer(ctx, tn, p.Host)
	if err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, peerTimeout)
	conn, err := tn.Dial(dctx, peer.Addr, Port)
	cancel()
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("node %s (%s) does not answer: %v", p.Host, peer.Device, err), Hint: "run: op node ls"}
	}
	defer conn.Close()
	// The stamp is decided by these inputs, in this order: auth.Role from this node's record of the caller;
	// onContainer (worker, no lead); pinned (a chief becomes a worker); topicOf (a worker's topic); lead (the lead's topic wins).
	// The role is the one this node's own record gives the caller. The receiver believes it as op's stamp.
	auth := s.srv.Authz().AuthorityOf(req.Caller)
	leadOf := ""
	if leadTopic != nil {
		leadOf = leadTopic(req.Caller)
	}
	lead := leadOf != ""
	if s.onContainer() {
		auth.Role, lead, leadOf = protocol.RoleWorker, false, ""
	}
	if auth.Role == protocol.RoleChief && !lead && pinned != nil && pinned() {
		auth.Role = protocol.RoleWorker // only the chief node stamps the root chief or its shells chief
	}
	if relay {
		// The owner's relayed call reaches the target as a peer chief from the owner's own node, never a lead or the chief node.
		self, lead, leadOf = strings.TrimPrefix(req.Caller.Device, DevicePrefix), false, ""
	}
	chiefNode := !relay && !s.onContainer() && (auth.Role == protocol.RoleChief || auth.Role == protocol.RoleOperator) && !lead && slices.Contains(s.srv.NodeRoles(), protocol.NodeRoleChief)
	st := &stamper{session: req.Caller.Session, role: auth.Role, node: self, lead: lead, chiefNode: chiefNode}
	// A terminal owner keeps its inner credential: the chief checks it as a peer login. A session never does.
	st.keepCredential = !relay && !s.onContainer() && req.Caller.Session == "" && auth.Role == protocol.RoleOperator
	if auth.Role == protocol.RoleWorker && topicOf != nil {
		st.topic = topicOf(auth.GUID)
	}
	if lead {
		st.topic = leadOf // a peer judges the lead's messages to workers by this topic
	}
	if auth.Role == protocol.RoleChief {
		st.shell = req.Caller.ShellStarter
	}
	if err := pump(ctx, b, conn, st); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadFrame, Message: err.Error()}
	}
	return nil, nil
}

// resolvePeer finds the one online op device whose hello names host (S4, D10).
func resolvePeer(ctx context.Context, tn peernet.Network, host string) (peernet.Peer, error) {
	peers, err := tn.Peers(ctx)
	if err != nil {
		return peernet.Peer{}, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error()}
	}
	var cands []peernet.Peer
	for _, p := range peers {
		if strings.HasPrefix(p.Device, DevicePrefix) && peerOnline(p) {
			cands = append(cands, p)
		}
	}
	var same []peernet.Peer
	rest := make([]peernet.Peer, 0, len(cands))
	for _, p := range cands {
		if p.Device == DevicePrefix+host {
			same = append(same, p)
		} else {
			rest = append(rest, p)
		}
	}
	// A recreated node leaves its old device on the tailnet under the same name, so more than one
	// device can carry the name and only a probe tells the live one. The tailnet lists peers in an
	// order that is not stable, so they are tried by last seen, newest first, then by node id: only
	// the hello name decides, and two devices that both answer give the same winner every time.
	sort.SliceStable(same, func(i, j int) bool { return seenBefore(same[j], same[i]) })
	silent := ""
	for _, p := range same {
		name, _ := peerName(ctx, tn, p)
		if name == host {
			return p, nil
		}
		if name == "" {
			silent = p.Device
		}
	}
	names := make([]string, len(rest))
	var wg sync.WaitGroup
	for i, p := range rest {
		wg.Add(1)
		go func() {
			defer wg.Done()
			names[i], _ = peerName(ctx, tn, p)
		}()
	}
	wg.Wait()
	var match []peernet.Peer
	for i, p := range rest {
		if names[i] == host {
			match = append(match, p)
		}
	}
	switch {
	case len(match) == 1:
		return match[0], nil
	case len(match) > 1:
		devices := make([]string, len(match))
		for i, p := range match {
			devices[i] = p.Device
		}
		return peernet.Peer{}, &protocol.Error{Code: protocol.CodeFailed,
			Message: fmt.Sprintf("%d nodes answer to %q: %s", len(match), host, strings.Join(devices, ", ")),
			Hint:    "rename one with its own op node join --name, then run op node ls"}
	case silent != "":
		return peernet.Peer{}, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("node %s (%s) does not answer", host, silent), Hint: "run: op node ls"}
	}
	return peernet.Peer{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("no node named %q on the tailnet", host), Hint: "run: op node ls"}
}

// seenBefore reports whether a was last seen earlier than b. A peer with no last-seen time
// ranks below one that has it; equal ones rank by node id, the higher id as the newer.
func seenBefore(a, b peernet.Peer) bool {
	switch {
	case a.LastSeen == nil && b.LastSeen != nil:
		return true
	case a.LastSeen != nil && b.LastSeen == nil:
		return false
	case a.LastSeen != nil && !a.LastSeen.Equal(*b.LastSeen):
		return a.LastSeen.Before(*b.LastSeen)
	}
	return a.ID < b.ID
}

// peerName is the name in the hello of the node at p, or "" and an error when it does not answer.
func peerName(ctx context.Context, tn peernet.Network, p peernet.Peer) (string, error) {
	h, err := HelloOf(ctx, tn, p.Addr)
	return h.Name, err
}

// HelloOf asks the node at addr for its hello result, within 5 s. A node that does not answer
// is an error. A name that breaks the host-name rule comes back empty.
func HelloOf(ctx context.Context, tn peernet.Network, addr netip.Addr) (protocol.HelloResult, error) {
	ctx, cancel := context.WithTimeout(ctx, peerTimeout)
	defer cancel()
	c, err := client.Connect(ctx, tailnetDialer{tn: tn, addr: addr}, "")
	if err != nil {
		return protocol.HelloResult{}, err
	}
	defer c.Close()
	h := c.Hello
	if ValidName(h.Name) != nil {
		h.Name = ""
	}
	return h, nil
}

type tailnetDialer struct {
	tn   peernet.Network
	addr netip.Addr
}

func (tailnetDialer) Kind() string { return "tailnet" }

func (tailnetDialer) Platform(context.Context) (transport.Platform, error) {
	return transport.Platform{}, errors.New("a probe has no platform")
}

func (tailnetDialer) Install(context.Context, io.Reader, string) (transport.Installed, error) {
	return transport.Installed{}, errors.New("a probe installs nothing")
}

func (d tailnetDialer) Dial(ctx context.Context) (io.ReadWriteCloser, error) {
	return d.tn.Dial(ctx, d.addr, Port)
}

type halfCloser interface{ CloseWrite() error }

// pump copies the caller's bytes to conn and conn's bytes to the caller until either side ends.
func pump(ctx context.Context, b *serve.Bytes, conn net.Conn, st *stamper) error {
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 32<<10)
		for {
			n, err := conn.Read(buf)
			if n > 0 && b.Data(buf[:n]) != nil {
				return
			}
			if err != nil {
				return
			}
		}
	}()
	recv := b.Recv()
	for {
		select {
		case f, ok := <-recv:
			if !ok {
				if hc, can := conn.(halfCloser); can {
					_ = hc.CloseWrite()
					select {
					case <-done:
					case <-ctx.Done():
					}
				}
				return nil
			}
			if f.Type != protocol.TypeData {
				continue
			}
			if err := st.write(conn, f.Data); err != nil {
				if errors.Is(err, errLineTooLong) {
					return err
				}
				return nil
			}
		case <-done:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// stamper rewrites the hello requests in the caller's byte stream and copies every other byte.
type stamper struct {
	session, role, node string
	lead                bool
	chiefNode           bool
	keepCredential      bool
	shell               string
	topic               string

	buf []byte
}

var errLineTooLong = fmt.Errorf("a line is longer than %d bytes", protocol.MaxFrameBytes)

func (s *stamper) write(w io.Writer, p []byte) error {
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			if len(s.buf)+len(p) > protocol.MaxFrameBytes {
				return errLineTooLong
			}
			s.buf = append(s.buf, p...)
			return nil
		}
		if len(s.buf)+i > protocol.MaxFrameBytes {
			return errLineTooLong
		}
		line := append(s.buf, p[:i+1]...)
		s.buf = s.buf[:0]
		p = p[i+1:]
		out := s.stamp(line)
		if len(out) == 0 {
			continue
		}
		if _, err := w.Write(out); err != nil {
			return err
		}
	}
	return nil
}

func (s *stamper) stamp(line []byte) []byte {
	var f protocol.Frame
	if json.Unmarshal(line, &f) != nil || f.Type != protocol.TypeRequest {
		return line
	}
	if f.Method != "hello" {
		return line
	}
	params := map[string]json.RawMessage{}
	if len(f.Params) > 0 && json.Unmarshal(f.Params, &params) != nil {
		return line
	}
	if params == nil {
		params = map[string]json.RawMessage{}
	}
	for key := range params {
		for _, stamped := range []string{"directive_left", "role", "node", "session", "credential", "token", "lead", "topic", "shell", "chief_node"} {
			if strings.EqualFold(key, stamped) && !(s.keepCredential && stamped == "credential") {
				delete(params, key)
				break
			}
		}
	}
	if s.session != "" {
		params["session"], _ = json.Marshal(s.session)
	}
	params["role"], _ = json.Marshal(s.role)
	if s.lead {
		params["lead"] = json.RawMessage("true")
	}
	if s.chiefNode {
		params["chief_node"] = json.RawMessage("true")
	}
	if s.shell != "" {
		params["shell"], _ = json.Marshal(s.shell)
	}
	if s.topic != "" {
		params["topic"], _ = json.Marshal(s.topic)
	}
	params["node"], _ = json.Marshal(s.node)
	raw, err := json.Marshal(params)
	if err != nil {
		return line
	}
	f.Params = raw
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if enc.Encode(f) != nil {
		return line
	}
	return out.Bytes()
}

// DialAs dials host over the tailnet as forward does and says hello with the authority of a: the
// role, session, lead and topic the node proved for the start's caller, and this node as the origin.
// It carries no directive window and no shell stamp. The node relays a start's brief this way, so the
// receiving node rates the brief by the caller's authority, never as the node's own client.
func (s *Service) DialAs(ctx context.Context, host, trace string, a session.StartAuthority) (*client.Conn, error) {
	hello := protocol.Hello{Session: a.Session, Role: a.Role, Lead: a.Lead, Topic: a.Topic}
	if s.onContainer() {
		hello.Role, hello.Lead, hello.Topic = protocol.RoleWorker, false, ""
	}
	return s.dialHost(ctx, host, trace, hello)
}

func (s *Service) dialHost(ctx context.Context, host, trace string, hello protocol.Hello) (*client.Conn, error) {
	_, cfg, tn, err := s.upTailnet(ctx)
	if err != nil {
		return nil, err
	}
	unreachable := func(why error) error {
		return &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("node %s does not answer: %v", host, why), Hint: "run: op node ls"}
	}
	peer, err := resolvePeer(ctx, tn, host)
	if err != nil {
		return nil, unreachable(err)
	}
	hello.Node = cfg.Name
	conn, err := s.connectHello(ctx, tn, peer.Addr, trace, hello)
	if err != nil {
		return nil, unreachable(err)
	}
	return conn, nil
}

func (s *Service) connectHello(ctx context.Context, tn peernet.Network, addr netip.Addr, trace string, hello protocol.Hello) (*client.Conn, error) {
	if hello.Node == "" {
		hello.Node = s.name()
	}
	dctx, cancel := context.WithTimeout(ctx, peerTimeout)
	defer cancel()
	return client.ConnectHello(dctx, tailnetDialer{tn: tn, addr: addr}, trace, hello)
}

// onContainer is true on a worker container node, which stamps worker on everything it relays: a process
// inside a container is never believed as the operator, the chief or a lead on another node.
func (s *Service) onContainer() bool { return s.srv != nil && s.srv.Container() }
