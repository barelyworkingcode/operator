package mesh

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
)

// NotifyPeer is an online op- peer the notifier may follow. ID is the tailnet's stable node id,
// so a rename of the peer keeps one follower.
type NotifyPeer struct {
	ID    string
	Name  string
	Roles []string
}

// NotifyPeers lists the online op- peers that let this node follow their events, with the
// roles of their hello, skipping any peer whose ID is in skip. internal/notify imports this
// package, so the notify.Source that wraps it lives where both can be imported.
func (s *Service) NotifyPeers(ctx context.Context, skip map[string]bool) ([]NotifyPeer, error) {
	_, _, tn, err := s.upTailnet(ctx)
	if err != nil {
		return []NotifyPeer{}, nil
	}
	list, err := tn.Peers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the tailnet peers: %w", err)
	}
	var cands []peernet.Peer
	for _, p := range list {
		if _, ok := opPeerName(p); ok && peerOnline(p) && !skip[peerID(p)] {
			cands = append(cands, p)
		}
	}
	found := make([]*NotifyPeer, len(cands))
	var wg sync.WaitGroup
	for i, p := range cands {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h, err := HelloOf(ctx, tn, p.Addr)
			if err != nil {
				return
			}
			name := h.Name
			if name == "" {
				name, _ = opPeerName(p)
			}
			if s.deniesEvents(ctx, tn, p, name) {
				return
			}
			found[i] = &NotifyPeer{ID: peerID(p), Name: name, Roles: slices.Clone(h.Roles)}
		}()
	}
	wg.Wait()
	peers := []NotifyPeer{}
	for _, f := range found {
		if f != nil {
			peers = append(peers, *f)
		}
	}
	return peers, nil
}

// DialPeer opens an operator connection to the online peer called name. The hello carries this
// node's own assertion, so the peer can tell the notifier from a worker.
func (s *Service) DialPeer(ctx context.Context, name string) (*client.Conn, error) {
	return s.dialPeer(ctx, telemetry.NewTrace(), name)
}

// deniedLog remembers which peers were already logged as denied, until one follows again.
var deniedLog sync.Map

// deniesEvents asks the peer for its last event seq as an operator. A peer that answers
// forbidden refuses this node's events: it is logged once at warn and not followed.
func (s *Service) deniesEvents(ctx context.Context, tn peernet.Network, p peernet.Peer, name string) bool {
	dctx, cancel := context.WithTimeout(ctx, peerTimeout)
	defer cancel()
	conn, err := s.connectHello(dctx, tn, p.Addr, telemetry.NewTrace(), protocol.Hello{Role: protocol.RoleChief})
	if err != nil {
		return false // the follow reports a peer that cannot be dialed
	}
	defer conn.Close()
	end := math.MaxInt32
	var res protocol.EventsResult
	err = conn.Call(dctx, "events", protocol.EventsParams{Since: &end}, &res)
	var perr *protocol.Error
	if errors.As(err, &perr) && perr.Code == protocol.CodeForbidden {
		if _, seen := deniedLog.LoadOrStore(s.denyKey(name), struct{}{}); !seen {
			_ = s.logger.Log(telemetry.Entry{Time: time.Now(), Level: "warn", Msg: "notify.follow", Op: "notify.follow", Status: "denied",
				Error: fmt.Sprintf("node %s refuses this node's events", name)})
		}
		return true
	}
	if err == nil {
		deniedLog.Delete(s.denyKey(name))
	}
	return false
}

func (s *Service) denyKey(name string) string { return s.stateDir + "\x00" + name }
