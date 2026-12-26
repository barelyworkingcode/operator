package mesh

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const upWait = 5 * time.Second

const StalePeerAfter = time.Hour

type PeersSelf struct {
	Name   string   `json:"name"`
	Device string   `json:"device"`
	Login  string   `json:"login"`
	Tags   []string `json:"tags"`
}

type PeerInfo struct {
	ID        string     `json:"id,omitempty"`
	Name      string     `json:"name"`
	Device    string     `json:"device"`
	State     string     `json:"state"`
	Tags      []string   `json:"tags"`
	Login     string     `json:"login"`
	LastSeen  *time.Time `json:"last_seen"`
	OpVersion string     `json:"op_version,omitempty"`
	OS        string     `json:"os,omitempty"`
	Arch      string     `json:"arch,omitempty"`
	Duplicate bool       `json:"duplicate,omitempty"`
	Roles     []string   `json:"roles,omitempty"`
	// CallerRole and OwnerLoginSet are what the peer's hello says about this node as its caller.
	CallerRole string `json:"caller_role,omitempty"`
	// NodeID is what the peer's hello shows.
	NodeID        string `json:"node_id,omitempty"`
	OwnerLoginSet *bool  `json:"owner_login_set,omitempty"`
	// Containers are the tailnet names of the peer's container hosts, from its hello.
	Containers     []string          `json:"containers,omitempty"`
	ContainerKinds map[string]string `json:"container_kinds,omitempty"`
}

type PeersResult struct {
	Self  PeersSelf  `json:"self"`
	Peers []PeerInfo `json:"peers"`
}

// VisiblePeers omits offline peers that share a name with an online peer or were
// last seen more than StalePeerAfter ago without a host record.
func VisiblePeers(peers []PeerInfo, known func(name string) bool, now time.Time) []PeerInfo {
	online := make(map[string]bool)
	for _, p := range peers {
		if p.State == "online" {
			online[p.Name] = true
		}
	}
	visible := make([]PeerInfo, 0, len(peers))
	cutoff := now.Add(-StalePeerAfter)
	for _, p := range peers {
		if p.State == "offline" && (online[p.Name] || (p.LastSeen != nil && p.LastSeen.Before(cutoff) && !known(p.Name))) {
			continue
		}
		visible = append(visible, p)
	}
	return visible
}

// peers answers once the tailnet runs, or after upWait with a failure.
func (s *Service) peers(ctx context.Context, req serve.Request) (any, error) {
	att, cfg, probed, err := s.probedPeers(ctx, 0)
	if err != nil {
		logListErr(s, "mesh.peers", req.Trace, err)
		return nil, err
	}
	res := PeersResult{
		Self:  PeersSelf{Name: cfg.Name, Device: att.identity.Device, Login: att.identity.Login, Tags: nonNil(att.identity.Tags)},
		Peers: probed,
	}
	s.log("info", "mesh.peers", req.Trace, nil)
	return res, nil
}

func logListErr(s *Service, op, trace string, err error) {
	var perr *protocol.Error
	if errors.As(err, &perr) && perr.Hint == "" {
		s.log("error", op, trace, err)
	}
}

func (s *Service) probedPeers(ctx context.Context, within time.Duration) (*attempt, Config, []PeerInfo, error) {
	att, cfg, tn, err := s.upTailnet(ctx)
	if err != nil {
		return nil, cfg, nil, err
	}
	list, err := tn.Peers(ctx)
	if err != nil {
		return nil, cfg, nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("list the tailnet peers: %v", err)}
	}
	if within > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, within)
		defer cancel()
	}
	return att, cfg, probePeers(ctx, tn, list), nil
}

func opPeerName(p peernet.Peer) (string, bool) {
	name, ok := strings.CutPrefix(p.Device, DevicePrefix)
	return name, ok && ValidName(name) == nil
}

func peerOnline(p peernet.Peer) bool {
	return p.Addr.IsValid() && (p.Online == nil || *p.Online)
}

func peerID(p peernet.Peer) string {
	if p.ID != "" {
		return p.ID
	}
	return p.Device
}

func onlinePeers(peers []PeerInfo, role string) []string {
	names := []string{}
	for _, p := range peers {
		if p.State == "online" && !p.Duplicate && (role == "" || slices.Contains(p.Roles, role)) {
			names = append(names, p.Name)
		}
	}
	return names
}

// upTailnet waits for the tailnet to run, up to upWait, and returns it with the attempt and the config.
// The error is a *protocol.Error, or the context's.
func (s *Service) upTailnet(ctx context.Context) (*attempt, Config, peernet.Network, error) {
	s.mu.Lock()
	att, cfg := s.att, s.cfg
	s.mu.Unlock()
	if att == nil {
		return nil, cfg, nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node has not joined the tailnet", Hint: "run: op node join"}
	}
	wait := time.NewTimer(upWait)
	defer wait.Stop()
	select {
	case <-att.done:
	case <-wait.C:
		return nil, cfg, nil, &protocol.Error{Code: protocol.CodeFailed, Message: "the node's tailnet is not up yet", Hint: "run: op node join, then run the command again"}
	case <-ctx.Done():
		return nil, cfg, nil, ctx.Err()
	}
	s.mu.Lock()
	tn := s.tailnet
	s.mu.Unlock()
	if att.err != nil || tn == nil {
		return nil, cfg, nil, &protocol.Error{Code: protocol.CodeFailed, Message: "the node's tailnet is not up", Hint: "run: op node join"}
	}
	return att, cfg, tn, nil
}

// probePeers dials every op- peer that is not marked offline, all at once, and returns them sorted by name.
func probePeers(ctx context.Context, tn peernet.Network, list []peernet.Peer) []PeerInfo {
	peers := []PeerInfo{}
	var dial []int
	var dialed []peernet.Peer
	for _, p := range list {
		name, ok := opPeerName(p)
		if !ok { // a device called op-local is not a peer called local
			continue
		}
		info := PeerInfo{
			ID: p.ID, Name: name, Device: p.Device, State: "offline",
			Tags: nonNil(p.Tags), Login: p.Login, LastSeen: p.LastSeen,
		}
		if peerOnline(p) {
			dial = append(dial, len(peers))
			dialed = append(dialed, p)
		}
		peers = append(peers, info)
	}
	var wg sync.WaitGroup
	for i, p := range dialed {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h, err := HelloOf(ctx, tn, p.Addr)
			if err != nil {
				return
			}
			if h.Name != "" && ValidName(h.Name) != nil {
				return
			}
			info := &peers[dial[i]]
			info.State, info.OpVersion, info.OS, info.Arch = "online", h.OpVersion, h.OS, h.Arch
			info.Roles = slices.Clone(h.Roles)
			info.NodeID = h.NodeID
			info.Containers, info.ContainerKinds = slices.Clone(h.Containers), h.ContainerKinds
			info.CallerRole, info.OwnerLoginSet = h.Caller.Role, h.OwnerLoginSet
			if h.Name != "" {
				info.Name = h.Name
			}
		}()
	}
	wg.Wait()
	// Sorted after the probes: a hello may replace Name, and the goroutines index peers by position.
	slices.SortStableFunc(peers, func(a, b PeerInfo) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Device, b.Device))
	})
	markDuplicates(peers)
	return peers
}

func markDuplicates(peers []PeerInfo) {
	count := map[string]int{}
	for _, p := range peers {
		if p.State == "online" {
			count[p.Name]++
		}
	}
	for i := range peers {
		peers[i].Duplicate = peers[i].State == "online" && count[peers[i].Name] > 1
	}
}

func nonNil(tags []string) []string {
	if tags == nil {
		return []string{}
	}
	return slices.Clone(tags)
}
