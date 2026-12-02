package mesh

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/telemetry"
)

type FindParams struct {
	Name string `json:"name"`
}

// FindResult names the online peers whose ps holds the session; this node is not in it.
type FindResult struct {
	Nodes []string `json:"nodes"`
}

// find answers mesh.find: the peers that hold the session.
func (s *Service) find(ctx context.Context, req serve.Request) (any, error) {
	var p FindParams
	if err := json.Unmarshal(req.Params, &p); err != nil || session.ValidName(p.Name) != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "mesh.find needs a session name", Hint: session.NameRule}
	}
	nodes, err := s.holders(ctx, req.Trace, p.Name)
	if err != nil {
		return nil, err
	}
	s.log("info", "mesh.find", req.Trace, nil)
	return FindResult{Nodes: nodes}, nil
}

// Holders is session.NameSource: the peers that hold name, and whether this node has joined a mesh.
// When the mesh cannot be asked, the answer is no holders and the failure is logged: a start goes on.
func (s *Service) Holders(ctx context.Context, name string) ([]string, bool) {
	s.mu.Lock()
	joined := s.att != nil
	s.mu.Unlock()
	if !joined {
		return nil, false
	}
	nodes, err := s.holders(ctx, "", name)
	if err != nil {
		s.log("warn", "mesh.holders", "", err)
	}
	return nodes, true
}

// holders asks each online, unduplicated peer for its sessions. A peer that does not answer within
// peerTimeout is left out.
func (s *Service) holders(ctx context.Context, trace, name string) ([]string, error) {
	_, _, tn, err := s.upTailnet(ctx)
	if err != nil {
		return nil, err
	}
	list, err := tn.Peers(ctx)
	if err != nil {
		s.log("error", "mesh.find", trace, err)
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("list the tailnet peers: %v", err)}
	}
	pctx, cancel := context.WithTimeout(ctx, peerTimeout)
	defer cancel()
	var peers []PeerInfo
	for _, peer := range probePeers(pctx, tn, list) {
		if peer.State == "online" && !peer.Duplicate {
			peers = append(peers, peer)
		}
	}
	holds := make([]bool, len(peers))
	var wg sync.WaitGroup
	for i, peer := range peers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := s.dialPeer(pctx, telemetry.NewTrace(), peer.Name)
			if err != nil {
				return
			}
			defer conn.Close()
			var res session.PsResult
			if err := conn.Call(pctx, "ps", struct{}{}, &res); err != nil {
				return
			}
			for _, row := range res.Sessions {
				if row.Name == name {
					holds[i] = true
					return
				}
			}
		}()
	}
	wg.Wait()
	nodes := []string{}
	for i, peer := range peers {
		if holds[i] {
			nodes = append(nodes, peer.Name)
		}
	}
	return nodes, nil
}
