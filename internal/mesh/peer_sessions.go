package mesh

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/telemetry"
)

// PeerSessions is the chief's node asking each peer for its ps rows, for the catch-up digest and the idle notices.
// A peer that is offline, or does not answer within peerTimeout, comes back unreachable. It returns
// nothing when this node has not joined a tailnet: it then knows no peers. With the tailnet down, or
// its peer list unread, the peers this node knows come back unreachable. Each peer is dialed once:
// its hello names it and the same connection carries ps.
func (s *Service) PeerSessions(ctx context.Context) []session.PeerView {
	s.mu.Lock()
	att := s.att
	s.mu.Unlock()
	if att == nil {
		return nil
	}
	select {
	case <-att.done:
	default:
		return nil
	}
	_, cfg, tn, err := s.upTailnet(ctx)
	if err != nil {
		return nil
	}
	list, err := tn.Peers(ctx)
	if err != nil {
		return nil
	}
	type entry struct {
		view   session.PeerView
		device string
		online bool
	}
	var entries []entry
	var dialed []peernet.Peer
	var dial []int
	for _, p := range list {
		if !strings.HasPrefix(p.Device, DevicePrefix) {
			continue
		}
		name := strings.TrimPrefix(p.Device, DevicePrefix)
		if ValidName(name) != nil {
			continue
		}
		if p.Addr.IsValid() && (p.Online == nil || *p.Online) {
			dial = append(dial, len(entries))
			dialed = append(dialed, p)
		}
		entries = append(entries, entry{view: session.PeerView{Node: name, LastSeen: p.LastSeen}, device: p.Device})
	}
	var wg sync.WaitGroup
	for i, p := range dialed {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, peerTimeout)
			defer cancel()
			conn, err := client.ConnectHello(pctx, tailnetDialer{tn: tn, addr: p.Addr}, telemetry.NewTrace(),
				protocol.Hello{Role: protocol.RoleChief, Node: cfg.Name})
			if err != nil {
				return
			}
			defer conn.Close()
			h := conn.Hello
			if h.Name != "" && ValidName(h.Name) != nil {
				return
			}
			e := &entries[dial[i]]
			e.online = true
			if h.Name != "" {
				e.view.Node = h.Name
			}
			var res session.PsResult
			if err := conn.Call(pctx, "ps", struct{}{}, &res); err != nil {
				return
			}
			e.view.Reachable, e.view.Sessions = true, res.Sessions
		}()
	}
	wg.Wait()
	// Sorted after the dials: a hello may replace the name, and the goroutines index entries by position.
	slices.SortStableFunc(entries, func(a, b entry) int {
		return cmp.Or(strings.Compare(a.view.Node, b.view.Node), strings.Compare(a.device, b.device))
	})
	count := map[string]int{}
	for _, e := range entries {
		if e.online {
			count[e.view.Node]++
		}
	}
	views := make([]session.PeerView, 0, len(entries))
	for _, e := range entries {
		if e.online && count[e.view.Node] > 1 {
			continue
		}
		views = append(views, e.view)
	}
	return views
}

// dialPeer opens a connection to a peer as this node's operator.
func (s *Service) dialPeer(ctx context.Context, trace, host string) (*client.Conn, error) {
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
	dctx, cancel := context.WithTimeout(ctx, peerTimeout)
	defer cancel()
	conn, err := client.ConnectHello(dctx, tailnetDialer{tn: tn, addr: peer.Addr}, trace,
		protocol.Hello{Role: protocol.RoleChief, Node: cfg.Name})
	if err != nil {
		return nil, unreachable(err)
	}
	return conn, nil
}

// RecordTopicReply records a completed turn on the node that started the worker.
func (s *Service) RecordTopicReply(ctx context.Context, node string, p session.TopicRecordParams) (session.TopicRecordResult, error) {
	return topicCall[session.TopicRecordResult](ctx, s, peerTimeout, node, "topic.record", p)
}

// StopTopicParticipant asks the node serving a worker to stop it for the explicit close of its topic.
func (s *Service) StopTopicParticipant(ctx context.Context, host string, p session.TopicStopParams) (session.StopResult, error) {
	return topicCall[session.StopResult](ctx, s, peerTimeout, host, "topic.stop", p)
}

// reapTimeout gives a slow container host enough time to destroy a topic's containers.
const reapTimeout = 60 * time.Second

// ReapTopicParticipant asks the node that serves a topic's containers to destroy them for the close of the topic.
func (s *Service) ReapTopicParticipant(ctx context.Context, host string, p session.TopicReapParams) (session.TopicReapResult, error) {
	return topicCall[session.TopicReapResult](ctx, s, reapTimeout, host, "topic.reap", p)
}

// RecordTopicAudit sends the coordinator of a topic one lifecycle row of a worker this node serves.
func (s *Service) RecordTopicAudit(ctx context.Context, node string, p session.TopicAuditRecordParams) (session.TopicAuditRecordResult, error) {
	return topicCall[session.TopicAuditRecordResult](ctx, s, peerTimeout, node, "topic.audit.record", p)
}

// topicCall dials host as this node's operator and runs one topic method within within.
func topicCall[R any](ctx context.Context, s *Service, within time.Duration, host, method string, p any) (R, error) {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	var result R
	conn, err := s.dialPeer(ctx, telemetry.NewTrace(), host)
	if err != nil {
		return result, err
	}
	defer conn.Close()
	err = conn.Call(ctx, method, p, &result)
	return result, err
}
