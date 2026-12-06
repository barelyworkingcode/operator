package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

type PutParams struct {
	Name         string   `json:"name"`
	Command      []string `json:"command,omitempty"`
	URL          string   `json:"url,omitempty"`
	Secret       string   `json:"secret,omitempty"`
	SecretHeader string   `json:"secret_header,omitempty"`
	Node         string   `json:"node,omitempty"`
}

type PutResult struct {
	MCP Status `json:"mcp"`
}

type RmParams struct {
	Name string `json:"name"`
}

type RmResult struct {
	Removed bool `json:"removed"`
}

type LsResult struct {
	MCPs     []Status       `json:"mcps"`
	Listener ListenerStatus `json:"listener"`
}

// Service serves mcp.put, mcp.rm and mcp.ls on a node and runs the registered servers.
type Service struct {
	stateDir string
	log      telemetry.Logger
	store    secret.Store
	sup      *Supervisor

	// ProjectExists says whether the node holds a project of that name. Nil means no project exists, so
	// grant and rotate fail closed.
	ProjectExists  func(name string) bool
	SessionProject func(protocol.Caller) string
	// Dial reaches a peer node by name; ProjectReaches says whether the chief sends a project to a tailnet device.
	Dial           func(ctx context.Context, node string) (*client.Conn, error)
	ProjectReaches func(project, node string) bool

	mu           sync.Mutex // one registry change at a time
	recMu        sync.Mutex // one reconcile at a time
	closeProject func(project string)
	lis          *listener // nil on a node with no tailnet support
	via          *viaClient
}

func (s *Service) closeConns(project string) {
	if s.closeProject != nil {
		s.closeProject(project)
	}
}

// NewService starts every entry the registry holds.
func NewService(stateDir string, store secret.Store, log telemetry.Logger) *Service {
	s := &Service{stateDir: stateDir, store: store, log: log, via: newViaClient()}
	s.sup = NewSupervisor(store, s.logLine)
	s.Reconcile()
	return s
}

func (s *Service) logLine(level, msg string, err error) {
	e := telemetry.Entry{Time: time.Now(), Level: level, Msg: msg, Op: "mcp", Status: "ok", Trace: telemetry.NewTrace()}
	if err != nil {
		e.Status, e.Error = "error", err.Error()
	}
	_ = s.log.Log(e)
}

func (s *Service) Register(srv *serve.Server) {
	srv.Handle("mcp.put", s.put)
	srv.Handle("mcp.rm", s.rm)
	srv.Handle("mcp.ls", s.ls)
	srv.Handle("mcp.endpoint", s.endpoint)
	srv.Handle("grant.put", s.grantPut)
	srv.Handle("grant.rm", s.grantRm)
	srv.Handle("grant.ls", s.grantLs)
	srv.Handle("credential.rotate", s.credentialRotate)
	s.registerVia(srv)
	s.registerRemote(srv)
}

func (s *Service) Close(context.Context) error {
	if s.lis != nil {
		s.lis.shutdown()
	}
	s.sup.Close()
	return nil
}

func badParams(shape string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeBadParams, Message: shape, Hint: "see docs/PROTOCOL.md"}
}

func registryErr(err error) error {
	switch {
	case errors.Is(err, ErrInvalid):
		return &protocol.Error{Code: protocol.CodeBadParams, Message: err.Error(), Hint: "run: op help mcp add"}
	case errors.Is(err, ErrExists):
		return &protocol.Error{Code: protocol.CodeExists, Message: err.Error(), Hint: "remove it first: op mcp rm <name>"}
	case errors.Is(err, ErrNotFound):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error(), Hint: "run: op mcp ls"}
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "check the disk and the permissions of the node's state folder"}
}

func (s *Service) put(ctx context.Context, req serve.Request) (any, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	var p PutParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "mcp.put takes a name and either a command or a URL with an optional secret binding", Hint: "run: op help mcp add"}
	}
	e := Entry{Name: p.Name, Command: p.Command, URL: p.URL, Secret: p.Secret, SecretHeader: p.SecretHeader, Node: p.Node}
	if err := Validate(e); err != nil {
		return nil, registryErr(err)
	}
	if e.Secret != "" {
		if _, err := httpSecret(s.store, e.Secret); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := Put(s.stateDir, e)
	if err != nil {
		return nil, registryErr(err)
	}
	s.logLine("info", "mcp "+e.Name+" added", nil)
	// The chief serves every MCP of its registry on its listener, a remote one included.
	if s.lis != nil {
		s.lis.arm()
	}
	if e.Node != "" {
		chiefpin.Changed()
		st := e.status(StateDown)
		st.Error = "starting on " + e.Node
		return PutResult{MCP: st}, nil
	}
	s.sup.Start(e)
	st, _ := s.sup.Status(e.Name)
	return PutResult{MCP: st}, nil
}

func httpSecret(store secret.Store, name string) (string, error) {
	if store == nil {
		return "", &protocol.Error{Code: protocol.CodeFailed, Message: "secret store is unavailable", Hint: "run: op secret ls"}
	}
	value, err := store.Get(name)
	var storeErr *secret.Error
	var pathErr *secret.PathReadError
	switch {
	case errors.Is(err, secret.ErrNotFound):
		return "", &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("no secret %q is stored", name), Hint: "run: op secret add " + name}
	case errors.As(err, &storeErr), errors.As(err, &pathErr):
		return "", &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "run: op secret ls"}
	case err != nil:
		return "", &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("cannot read secret %q", name), Hint: "run: op secret ls"}
	case strings.ContainsAny(value, "\r\n\x00"):
		return "", &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("secret %q cannot be sent in an HTTP header", name), Hint: "replace it with a single-line value: op secret add " + name + " --replace"}
	}
	return value, nil
}

func (s *Service) rm(_ context.Context, req serve.Request) (any, error) {
	var p RmParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`mcp.rm params are {"name": "<name>"}`)
	}
	if err := s.guard(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Grants go first: a failure here leaves the MCP registered and the rules in place, and a rule that
	// outlived its MCP would be inherited by a later MCP of the same name.
	hit, recErr, err := DropMCP(s.stateDir, p.Name, callerWho(req.Caller))
	if err != nil {
		return nil, registryErr(err)
	}
	// A narrowing is never held back by the record: the rules are gone, and a record that fails is logged.
	if recErr != nil {
		s.logLine("error", "record drop", recErr)
	}
	for _, project := range hit {
		s.closeConns(project)
	}
	if err := Remove(s.stateDir, p.Name); err != nil {
		return nil, registryErr(err)
	}
	s.sup.Stop(p.Name)
	chiefpin.Changed()
	s.logLine("info", "mcp "+p.Name+" removed", nil)
	return RmResult{Removed: true}, nil
}

func (s *Service) ls(ctx context.Context, req serve.Request) (any, error) {
	// A pinned node lists what it runs for the chief; the chief or a standalone node lists its whole registry.
	_, pinned := s.pinnedChief()
	var listed []Entry
	var err error
	if pinned {
		listed, err = s.entries()
	} else {
		var f File
		f, err = Load(s.stateDir)
		listed = f.MCPs
	}
	if err != nil {
		return nil, registryErr(err)
	}
	out := LsResult{MCPs: []Status{}, Listener: ListenerStatus{State: listenOff}}
	if s.lis != nil {
		out.Listener = s.lis.status()
	}
	for _, e := range listed {
		if e.Node != "" && !pinned {
			out.MCPs = append(out.MCPs, s.remoteStatus(ctx, e))
			continue
		}
		st, ok := s.sup.Status(e.Name)
		if !ok {
			st = e.status(StateDown)
		}
		out.MCPs = append(out.MCPs, st)
	}
	return out, nil
}
