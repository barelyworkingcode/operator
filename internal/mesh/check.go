package mesh

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const checkWait = 60 * time.Second

type CheckParams struct {
	Key  string   `json:"key"`
	Tags []string `json:"tags"`
}

type CheckResult struct {
	Device  string   `json:"device"`
	Tags    []string `json:"tags"`
	Removed bool     `json:"removed"`
	// TLS is "ok", "magicdns_off", "https_off" or "unknown": what the check node's CertName said.
	TLS string `json:"tls"`
}

// check joins a throwaway ephemeral node with the key, reads the tags the tailnet gave it, and logs
// it out. The node has its own state folder, removed on return; the key is never logged or echoed.
func (s *Service) check(ctx context.Context, req serve.Request) (any, error) {
	var p CheckParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Key == "" || len(p.Tags) == 0 {
		return nil, badParams("see docs/PROTOCOL.md", "mesh.check params are key and tags")
	}
	s.mu.Lock()
	cfg, ok, newTailnet := s.cfg, s.hasCfg, s.newTailnet
	s.mu.Unlock()
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node has not joined the tailnet", Hint: "run: op node join"}
	}
	if newTailnet == nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this op has no tailnet support"}
	}
	res, err := s.runCheck(ctx, req.Trace, newTailnet, cfg, p)
	if err != nil {
		msg := redact(err.Error(), p.Key)
		s.log("error", "mesh.check", req.Trace, errors.New(msg))
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: msg}
	}
	s.log("info", "mesh.check", req.Trace, nil)
	return res, nil
}

func (s *Service) runCheck(ctx context.Context, trace string, newTailnet func(kind, loopDir string) (peernet.Network, error), cfg Config, p CheckParams) (CheckResult, error) {
	var suffix [3]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return CheckResult{}, fmt.Errorf("name the check node: %w", err)
	}
	dir, err := os.MkdirTemp("", "op-check-")
	if err != nil {
		return CheckResult{}, fmt.Errorf("create the check node's folder: %w", err)
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, checkWait)
	defer cancel()
	tn, err := newTailnet(cfg.Net, cfg.LoopDir)
	if err != nil {
		return CheckResult{}, err
	}
	defer tn.Close()
	id, err := tn.Up(ctx, peernet.JoinSpec{
		Dir:        dir,
		Hostname:   "op-setup-check-" + hex.EncodeToString(suffix[:]),
		ControlURL: cfg.ControlURL,
		AuthKey:    p.Key,
		Ephemeral:  true,
		Tags:       p.Tags,
	}, nil)
	if err != nil {
		return CheckResult{}, fmt.Errorf("join the check node: %w", err)
	}
	res := CheckResult{Device: id.Device, Tags: nonNil(id.Tags), TLS: tlsState(tn)}
	if lv, ok := tn.(peernet.Leaver); ok {
		if err := lv.Logout(ctx); err != nil {
			s.log("error", "mesh.check", trace, fmt.Errorf("log out the check node: %w", err))
		} else {
			res.Removed = true
		}
	}
	return res, nil
}

// tlsState reads the certificate domain while the check node is still up; the answer is gone after logout.
func tlsState(tn peernet.Network) string {
	_, err := certName(tn)
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, peernet.ErrNoMagicDNS):
		return "magicdns_off"
	case errors.Is(err, peernet.ErrNoHTTPS):
		return "https_off"
	}
	return "unknown"
}
