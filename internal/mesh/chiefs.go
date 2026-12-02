package mesh

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/zero"
)

type ChiefsResult struct {
	Nodes []string `json:"nodes"`
	// Offline names the node a chief was last seen on when it is a peer that is now offline and no chief answers.
	Offline string `json:"offline,omitempty"`
}

// chiefs names the online, unduplicated peers that hold a live chief session. A worker may
// call it, which it may not do for mesh.peers.
func (s *Service) chiefs(ctx context.Context, req serve.Request) (any, error) {
	_, _, tn, err := s.upTailnet(ctx)
	if err != nil {
		return nil, err
	}
	list, err := tn.Peers(ctx)
	if err != nil {
		s.log("error", "mesh.chiefs", req.Trace, err)
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("list the tailnet peers: %v", err)}
	}
	res := ChiefsResult{Nodes: []string{}}
	probed := probePeers(ctx, tn, list)
	for _, p := range probed {
		if p.State == "online" && !p.Duplicate && slices.Contains(p.Roles, protocol.NodeRoleChief) {
			res.Nodes = append(res.Nodes, p.Name)
		}
	}
	switch len(res.Nodes) {
	case 1:
		if err := s.outbox.SetChief(res.Nodes[0]); err != nil {
			s.log("warn", "mesh.chiefs", req.Trace, fmt.Errorf("remember the chief node: %w", err))
		}
	case 0:
		if last, ok := s.outbox.Chief(); ok {
			for _, p := range probed {
				if p.Name == last && p.State == "offline" && !p.Duplicate {
					res.Offline = last
				}
			}
		}
	}
	s.log("info", "mesh.chiefs", req.Trace, nil)
	return res, nil
}

// ChiefCheckWithin bounds the question to every peer; the peers are asked at once, so it is the
// bound for each.
const ChiefCheckWithin = 2 * time.Second

// ChiefPeers names the online peers that answer as chief, each asked at once and given ChiefCheckWithin.
func (s *Service) ChiefPeers(ctx context.Context) ([]string, error) {
	_, _, tn, err := s.upTailnet(ctx)
	if err != nil {
		s.log("warn", "mesh.chiefs", "", err)
		return nil, errors.New("no chief found on the tailnet")
	}
	list, err := tn.Peers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the tailnet peers: %w", err)
	}
	pctx, cancel := context.WithTimeout(ctx, ChiefCheckWithin)
	defer cancel()
	var names []string
	for _, p := range probePeers(pctx, tn, list) {
		if p.State == "online" && !p.Duplicate && slices.Contains(p.Roles, protocol.NodeRoleChief) {
			names = append(names, p.Name)
		}
	}
	return names, nil
}

// ChiefPeer names the one peer that answers as chief, for a node that holds no configuration of its own.
// held is the node its held copy came from: it stays the choice while it still answers as chief. With
// none, or with several and no held one among them, it errors and the node keeps what it has.
func (s *Service) ChiefPeer(ctx context.Context, held string) (string, error) {
	names, err := s.ChiefPeers(ctx)
	if err != nil {
		return "", err
	}
	switch {
	case held != "" && slices.Contains(names, held):
		return held, nil
	case len(names) == 1:
		if err := s.outbox.SetChief(names[0]); err != nil {
			s.log("warn", "mesh.chiefs", "", fmt.Errorf("remember the chief node: %w", err))
		}
		return names[0], nil
	case len(names) == 0:
		return "", errors.New("no peer answers as chief")
	}
	return "", fmt.Errorf("%d peers answer as chief: %s", len(names), strings.Join(names, ", "))
}

// OnlinePeers names the online, unduplicated peers, each asked at once and given ChiefCheckWithin.
func (s *Service) OnlinePeers(ctx context.Context) ([]string, error) {
	_, _, tn, err := s.upTailnet(ctx)
	if err != nil {
		return nil, errors.New("this node is not on the tailnet")
	}
	list, err := tn.Peers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the tailnet peers: %w", err)
	}
	pctx, cancel := context.WithTimeout(ctx, ChiefCheckWithin)
	defer cancel()
	names := []string{}
	for _, p := range probePeers(pctx, tn, list) {
		if p.State == "online" && !p.Duplicate {
			names = append(names, p.Name)
		}
	}
	return names, nil
}

// KnownPeer reports that a peer of that name is on the tailnet, online or not.
func (s *Service) KnownPeer(ctx context.Context, name string) bool {
	_, _, tn, err := s.upTailnet(ctx)
	if err != nil {
		return false
	}
	list, err := tn.Peers(ctx)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(list, func(p peernet.Peer) bool { return p.Device == DevicePrefix+name })
}

// ZeroChief is the Protocol Zero client of the one online op- peer that carries TagChief. It reads the
// peer list only and sends no hello, so a chief that refuses this node's protocol still answers. With
// none or several it errors, and the caller sits.
func (s *Service) ZeroChief(ctx context.Context) (*zero.Client, error) {
	_, _, tn, err := s.upTailnet(ctx)
	if err != nil {
		return nil, errors.New("this node is not on the tailnet")
	}
	list, err := tn.Peers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the tailnet peers: %w", err)
	}
	var found []peernet.Peer
	for _, p := range list {
		if !strings.HasPrefix(p.Device, DevicePrefix) || ValidName(strings.TrimPrefix(p.Device, DevicePrefix)) != nil {
			continue
		}
		if p.Addr.IsValid() && (p.Online == nil || *p.Online) && slices.Contains(p.Tags, protocol.TagChief) {
			found = append(found, p)
		}
	}
	if len(found) != 1 {
		return nil, fmt.Errorf("%d online peers carry %s", len(found), protocol.TagChief)
	}
	addr := found[0].Addr
	return &zero.Client{Dial: func(ctx context.Context) (net.Conn, error) { return tn.Dial(ctx, addr, zero.Port) }}, nil
}
