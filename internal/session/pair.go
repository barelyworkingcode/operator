package session

import (
	"context"
	"encoding/json"
	"fmt"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// PairParams are the params of pair and unpair.
type PairParams struct {
	A string `json:"a"`
	B string `json:"b"`
	// Host names the peer node that holds B; empty when both sessions are on this node. Over the tailnet B is on the calling node and Host is not read.
	Host string `json:"host,omitempty"`
}

type PairResult struct {
	Pair    authz.Pair `json:"pair"`
	Changed bool       `json:"changed"`
}

type PairsResult struct {
	Pairs []authz.Pair `json:"pairs"`
}

type PruneResult struct {
	Removed []authz.Pair `json:"removed"`
}

// Keeps is authz.Keeper: a pair outlives a stop, but not a kill or a terminal session's end.
func (m *Manager) Keeps(guid string) bool {
	recs, complete, err := m.listChecked()
	if err != nil {
		return true // a failed read must not erase a pair
	}
	for _, rec := range recs {
		if rec.Meta().GUID == guid {
			return !(rec.Status().State.Ended() && isTerminalSession(rec))
		}
	}
	return !complete // an unreadable folder may hold the guid
}

func (m *Manager) registerPairs(srv *serve.Server) {
	srv.Handle("pair", func(ctx context.Context, req serve.Request) (any, error) { return m.pair(ctx, srv.Authz(), req) })
	srv.Handle("unpair", func(ctx context.Context, req serve.Request) (any, error) { return m.unpair(ctx, srv.Authz(), req) })
	srv.Handle("pairs", func(context.Context, serve.Request) (any, error) {
		ps, err := srv.Authz().Pairs()
		return PairsResult{ps}, failed(err)
	})
	srv.Handle("pairs.prune", func(_ context.Context, req serve.Request) (any, error) {
		removed, err := srv.Authz().PrunePairs()
		return PruneResult{removed}, failed(err)
	})
	m.pairs = srv.Authz()
	m.sweepPairs("node start")
}

// sweepPairs drops the pairs of sessions that are gone. It runs at node start and after a kill.
func (m *Manager) sweepPairs(why string) {
	if m.pairs == nil {
		return
	}
	removed, err := m.pairs.PrunePairs()
	if err != nil {
		m.log("", "pair.sweep", "error", "pair sweep failed", "", err)
		return
	}
	for _, p := range removed {
		m.log("", "pair.sweep", "info", fmt.Sprintf("pair %s (%s, %s) ended at %s", p.ID, p.A.Name, p.B.Name, why), "", nil)
	}
}

// pairParty resolves a name to a party. Pair needs a live session; unpair only needs the guid, so an
// ended session that can be resumed can still be unpaired.
func (m *Manager) pairParty(name string, forPair bool) (authz.Party, error) {
	rec, _, err := m.Lookup(name)
	if err != nil {
		return authz.Party{}, err
	}
	if !forPair {
		return authz.Party{GUID: rec.Meta().GUID, Name: rec.Name()}, nil
	}
	if st := rec.Status(); st.State.Ended() {
		return authz.Party{}, &protocol.Error{
			Code: protocol.CodeNotFound, Message: fmt.Sprintf("session local/%s has ended, so it cannot be paired", name), Hint: "run: op ps",
		}
	}
	meta := rec.Meta()
	return authz.Party{GUID: meta.GUID, Name: rec.Name()}, nil
}

func (m *Manager) pairParties(p PairParams, forPair bool) (a, b authz.Party, err error) {
	if a, err = m.pairParty(p.A, forPair); err != nil {
		return a, b, err
	}
	b, err = m.pairParty(p.B, forPair)
	return a, b, err
}

func decodePair(req serve.Request) (PairParams, error) {
	var p PairParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.A == "" || p.B == "" || (p.Host == "" && p.A == p.B) {
		return p, badParams(`params are {"a", "b"}: two different session names, and "host" when b is on a peer`)
	}
	return p, nil
}

// remotePair runs a pair or unpair that names a session on another node: this node records that the
// session p.B there may send to the local session p.A. Over the tailnet the other node is the caller's
// device and p.Host is not read; otherwise it is the peer called p.Host.
func (m *Manager) remotePair(am *authz.Manager, req serve.Request, p PairParams, forPair bool) (any, error) {
	origin := authz.PeerOrigin("op-" + p.Host) // the device name of a node (mesh.DevicePrefix)
	if req.Caller.Carrier == protocol.CarrierTailnet {
		origin = authz.PeerOrigin(req.Caller.Device)
	}
	a, err := m.pairParty(p.A, forPair)
	if err != nil {
		return nil, err
	}
	if forPair {
		pair, created, err := am.AddRemotePair(a, origin, p.B)
		return PairResult{Pair: pair, Changed: created}, failed(err)
	}
	removed, err := am.RemoveRemotePair(a.GUID, origin, p.B)
	return PairResult{Changed: removed}, failed(err)
}

func (m *Manager) pair(ctx context.Context, am *authz.Manager, req serve.Request) (any, error) {
	p, err := decodePair(req)
	if err != nil {
		return nil, err
	}
	if p.Host != "" {
		return m.remotePair(am, req, p, true)
	}
	a, b, err := m.pairParties(p, true)
	if err != nil {
		return nil, err
	}
	made, created, err := am.AddPair(a, b)
	if err != nil {
		return nil, failed(err)
	}
	return PairResult{Pair: made, Changed: created}, nil
}

func (m *Manager) unpair(ctx context.Context, am *authz.Manager, req serve.Request) (any, error) {
	p, err := decodePair(req)
	if err != nil {
		return nil, err
	}
	if p.Host != "" {
		return m.remotePair(am, req, p, false)
	}
	a, b, err := m.pairParties(p, false)
	if err != nil {
		return nil, err
	}
	removed, err := am.RemovePair(a.GUID, b.GUID)
	if err != nil {
		return nil, failed(err)
	}
	return PairResult{Changed: removed}, nil
}
