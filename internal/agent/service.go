package agent

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

type LsResult struct {
	Agents []Entry `json:"agents"`
}

type ShowParams struct {
	Name string `json:"name"`
}

type ShowResult struct {
	Snapshot    Snapshot `json:"snapshot"`
	Description string   `json:"description"`
}

// Service serves agent.ls and agent.show on a node. Both only read.
type Service struct {
	store *Store
	log   telemetry.Logger
}

func NewService(stateDir string, logger telemetry.Logger) *Service {
	return &Service{store: Open(stateDir), log: logger}
}

func (s *Service) Register(srv *serve.Server) {
	srv.Handle("agent.ls", s.ls)
	srv.Handle("agent.show", s.show)
}

func (s *Service) Close(context.Context) error { return nil }

func (s *Service) ls(_ context.Context, _ serve.Request) (any, error) {
	entries, err := s.store.List()
	if err != nil {
		return nil, s.fail("agent.ls", err)
	}
	return LsResult{Agents: entries}, nil
}

func (s *Service) show(_ context.Context, req serve.Request) (any, error) {
	var p ShowParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `agent.show params are {"name": "<name>"}`, Hint: "see docs/PROTOCOL.md"}
	}
	snap, err := s.store.Resolve(p.Name)
	if err != nil {
		return nil, s.fail("agent.show", err)
	}
	meta, _, _ := Parse(snap.Files) // Resolve verified it
	return ShowResult{Snapshot: snap, Description: meta.Description}, nil
}

func (s *Service) fail(op string, err error) error {
	var nf *NotFoundError
	if errors.As(err, &nf) {
		return &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error(), Hint: "run: op agent ls"}
	}
	if s.log != nil {
		_ = s.log.Log(telemetry.Entry{Time: time.Now(), Level: "error", Msg: op, Op: op, Status: "error", Error: err.Error(), Trace: telemetry.NewTrace()})
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "fix or remove that file under the node's agents folder, then run: op agent ls"}
}
