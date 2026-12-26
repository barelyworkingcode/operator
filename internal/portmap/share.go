package portmap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

// ShareRule is one persistent shared-service rule as a node holds it: every node but the source listens on
// 127.0.0.1:<LocalPort> and forwards to the source node's loopback <Source.Port>. Worker container nodes take
// part only when Containers is set.
type ShareRule struct {
	ID         string    `json:"id"` // 8 lowercase hex, made by the CLI
	Name       string    `json:"name"`
	Source     End       `json:"source"`
	LocalPort  int       `json:"local_port"`
	Containers bool      `json:"containers,omitempty"`
	Enabled    bool      `json:"enabled"`
	Created    time.Time `json:"created"`
}

type shareFile struct {
	Shares []ShareRule `json:"shares"`
}

var shareNamePattern = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

func (s *Service) sharePath() string {
	if s.StateDir == "" {
		return ""
	}
	return filepath.Join(s.StateDir, "shares.json")
}

func (s *Service) loadShares() ([]ShareRule, error) {
	path := s.sharePath()
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f shareFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	return f.Shares, nil
}

func (s *Service) saveShares(all []ShareRule) error {
	path := s.sharePath()
	if path == "" {
		return nil
	}
	if err := atomicfile.WriteJSON(path, shareFile{Shares: append([]ShareRule{}, all...)}, 0o600); err != nil {
		return rpcErr(protocol.CodeFailed, "check the space and the permissions of ~/.op", "%v", err)
	}
	return nil
}

func rpcErr(code, hint, format string, a ...any) *protocol.Error {
	return &protocol.Error{Code: code, Message: fmt.Sprintf(format, a...), Hint: hint}
}

func shareNotFound(name string) *protocol.Error {
	return rpcErr(protocol.CodeNotFound, "run: op port share ls", "no share named %s", name)
}

func findShare(all []ShareRule, name string) int {
	for i, r := range all {
		if r.Name == name {
			return i
		}
	}
	return -1
}

func (s *Service) nodeName() (string, bool) {
	if s.StateDir == "" {
		return "", false
	}
	cfg, joined, err := mesh.LoadConfig(s.StateDir)
	return cfg.Name, err == nil && joined && cfg.Name != ""
}

// applyShare installs the held end of an enabled rule for this node. The caller holds s.mu. It returns
// false without installing when the node has no mesh name or the rule is disabled.
func (s *Service) applyShare(r ShareRule, name string) error {
	if !r.Enabled {
		return nil
	}
	if _, dup := s.maps[r.ID]; dup {
		return nil
	}
	h := &held{share: true, containers: r.Containers, conns: map[net.Conn]struct{}{}}
	if name == r.Source.Node {
		h.Map = Map{ID: r.ID, Src: End{Node: r.Source.Node, Port: r.LocalPort}, Dst: r.Source, Name: r.Name}
		h.side = sideDst
	} else {
		h.Map = Map{ID: r.ID, Src: End{Node: name, Port: r.LocalPort}, Dst: r.Source, Name: r.Name}
		h.side = sideSrc
		h.Created = r.Created
		if err := s.installSrc(h); err != nil {
			return err
		}
	}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	if s.maps == nil {
		s.maps = map[string]*held{}
	}
	s.maps[h.ID] = h
	return nil
}

func (s *Service) shareAdd(_ context.Context, req serve.Request) (any, error) {
	var r ShareRule
	if err := json.Unmarshal(req.Params, &r); err != nil {
		return nil, badParams(`share.add params are {"id","name","source":{"node","port"},"local_port"}`)
	}
	switch {
	case !idPattern.MatchString(r.ID):
		return nil, badParams("share.add id must be 8 lowercase hex characters")
	case !shareNamePattern.MatchString(r.Name):
		return nil, badParams("share.add name must be 1 to 40 characters of a-z, 0-9 and -")
	case r.Source.Node == "" || !validPort(r.Source.Port):
		return nil, badParams("share.add source must be a node and a port from 1 to 65535")
	case !validPort(r.LocalPort):
		return nil, badParams("share.add local_port must be 1 to 65535")
	}
	name, joined := s.nodeName()
	s.mu.Lock()
	all, err := s.loadShares()
	if err != nil {
		s.mu.Unlock()
		return nil, rpcErr(protocol.CodeFailed, "fix ~/.op/shares.json, then run the command again", "shares.json cannot be read: %v", err)
	}
	if findShare(all, r.Name) >= 0 {
		s.mu.Unlock()
		return nil, &protocol.Error{Code: protocol.CodeExists, Message: "share " + r.Name + " exists"}
	}
	r.Created = time.Now().UTC()
	if joined {
		if err := s.applyShare(r, name); err != nil {
			s.mu.Unlock()
			return nil, &protocol.Error{Code: protocol.CodeExists, Message: fmt.Sprintf("127.0.0.1:%d is in use on %s", r.LocalPort, name)}
		}
	}
	all = append(all, r)
	if err := s.saveShares(all); err != nil {
		if h := s.maps[r.ID]; h != nil {
			delete(s.maps, r.ID)
			h.close()
		}
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()
	s.shareAudit("share.add", r, req.Trace)
	return r, nil
}

func (s *Service) shareLs(_ context.Context, req serve.Request) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.loadShares()
	if err != nil {
		return nil, rpcErr(protocol.CodeFailed, "fix ~/.op/shares.json, then run the command again", "shares.json cannot be read: %v", err)
	}
	if req.Caller.Role == protocol.RoleWorker {
		all = slices.DeleteFunc(all, func(r ShareRule) bool { return !r.Containers })
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Created.Before(all[j].Created) })
	return map[string]any{"shares": all}, nil
}

// Pull adds the chief's container shares that this worker container node does not hold. A held rule of the same
// name goes first: it is an older one that a stopped container brought back, and it keeps the name and the port.
func (s *Service) Pull(ctx context.Context, chief string) error {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	conn, err := s.Dial.DialPeer(ctx, chief)
	if err != nil {
		return err
	}
	defer conn.Close()
	var res shareFile
	if err := conn.Call(ctx, "share.ls", struct{}{}, &res); err != nil {
		return err
	}
	s.mu.Lock()
	local, err := s.loadShares()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range res.Shares {
		i := findShare(local, r.Name)
		if i >= 0 && local[i].ID == r.ID {
			continue
		}
		p, err := json.Marshal(r)
		if err != nil {
			return err
		}
		if i >= 0 {
			if _, err := s.shareRm(ctx, serve.Request{Params: p}); err != nil {
				errs = append(errs, err)
			}
		}
		if _, err := s.shareAdd(ctx, serve.Request{Params: p}); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Service) shareSetEnabled(req serve.Request, enabled bool) (any, error) {
	var p struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`share.enable params are {"name"}`)
	}
	name, joined := s.nodeName()
	s.mu.Lock()
	all, err := s.loadShares()
	if err != nil {
		s.mu.Unlock()
		return nil, rpcErr(protocol.CodeFailed, "fix ~/.op/shares.json, then run the command again", "shares.json cannot be read: %v", err)
	}
	i := findShare(all, p.Name)
	if i < 0 {
		s.mu.Unlock()
		return nil, shareNotFound(p.Name)
	}
	r := all[i]
	if r.Enabled == enabled {
		s.mu.Unlock()
		return r, nil
	}
	if enabled && joined {
		r.Enabled = true
		if err := s.applyShare(r, name); err != nil {
			s.mu.Unlock()
			return nil, &protocol.Error{Code: protocol.CodeExists, Message: fmt.Sprintf("127.0.0.1:%d is in use on %s", r.LocalPort, name)}
		}
	}
	if !enabled {
		if h := s.maps[r.ID]; h != nil {
			delete(s.maps, r.ID)
			h.close()
		}
	}
	r.Enabled = enabled
	all[i] = r
	if err := s.saveShares(all); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()
	op := "share.disable"
	if enabled {
		op = "share.enable"
	}
	s.shareAudit(op, r, req.Trace)
	return r, nil
}

func (s *Service) shareEnable(_ context.Context, req serve.Request) (any, error) {
	return s.shareSetEnabled(req, true)
}

func (s *Service) shareDisable(_ context.Context, req serve.Request) (any, error) {
	return s.shareSetEnabled(req, false)
}

func (s *Service) shareRm(_ context.Context, req serve.Request) (any, error) {
	var p struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`share.rm params are {"name"}`)
	}
	s.mu.Lock()
	all, err := s.loadShares()
	if err != nil {
		s.mu.Unlock()
		return nil, rpcErr(protocol.CodeFailed, "fix ~/.op/shares.json, then run the command again", "shares.json cannot be read: %v", err)
	}
	i := findShare(all, p.Name)
	if i < 0 {
		s.mu.Unlock()
		return nil, shareNotFound(p.Name)
	}
	r := all[i]
	if h := s.maps[r.ID]; h != nil {
		delete(s.maps, r.ID)
		h.close()
	}
	all = append(all[:i], all[i+1:]...)
	if err := s.saveShares(all); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()
	s.shareAudit("share.rm", r, req.Trace)
	return map[string]any{"name": r.Name, "removed": true}, nil
}

// restoreShares re-installs the enabled persisted rules at node start. A bind failure keeps the rule and
// never fails the start: the listener comes back when the port is free.
func (s *Service) restoreShares() {
	name, joined := s.nodeName()
	if !joined {
		return
	}
	all, err := s.loadShares()
	if err != nil {
		s.logShare("share.restore", ShareRule{}, "error", "shares.json cannot be read: %v", err)
		return
	}
	for _, r := range all {
		if !r.Enabled {
			continue
		}
		if s.applyRestore(r, name) {
			continue
		}
		// A handover restart registers the new node while the old one still holds the port. Retry
		// in the background until the old listener is gone; a genuinely taken port gives up.
		go s.retryRestore(r, name)
	}
}

// applyRestore re-reads the current rule under the lock and installs it only when it is still
// persisted, enabled and the same id as the one captured at node start. A rule removed or disabled
// during a handover retry window must not be resurrected. It reports whether no retry is needed.
func (s *Service) applyRestore(r ShareRule, name string) bool {
	s.mu.Lock()
	all, err := s.loadShares()
	if err != nil {
		s.mu.Unlock()
		s.logShare("share.restore", r, "error", "shares.json cannot be read: %v", err)
		return false
	}
	i := findShare(all, r.Name)
	if i < 0 || !all[i].Enabled || all[i].ID != r.ID {
		s.mu.Unlock()
		return true
	}
	cur := all[i]
	err = s.applyShare(cur, name)
	s.mu.Unlock()
	if err != nil {
		s.logShare("share.restore", cur, "error", "127.0.0.1:%d is in use on %s", cur.LocalPort, name)
		return false
	}
	s.logShare("share.restore", cur, "ok", "")
	return true
}

func (s *Service) retryRestore(r ShareRule, name string) {
	for i := 0; i < 40; i++ {
		time.Sleep(250 * time.Millisecond)
		if s.applyRestore(r, name) {
			return
		}
	}
}

func (s *Service) shareAudit(op string, r ShareRule, trace string) {
	s.logShare(op, r, "ok", "")
}

func (s *Service) logShare(op string, r ShareRule, status, format string, a ...any) {
	if s.Logger == nil {
		return
	}
	msg := fmt.Sprintf("share %s %s:%d as localhost:%d", r.Name, r.Source.Node, r.Source.Port, r.LocalPort)
	if format != "" {
		msg += ": " + fmt.Sprintf(format, a...)
	}
	_ = s.Logger.Log(telemetry.Entry{Time: time.Now(), Level: "info", Op: op, Status: status, Trace: telemetry.NewTrace(), Msg: msg})
}
