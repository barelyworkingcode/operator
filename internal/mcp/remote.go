package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// RunParams is mcp.run: the chief asks the node that runs an MCP to call one tool, after its own check.
type RunParams struct {
	MCP       string              `json:"mcp"`
	Tool      string              `json:"tool"`
	Arguments json.RawMessage     `json:"arguments,omitempty"`
	Meta      map[string][]string `json:"meta,omitempty"`
}

// CallAsParams is mcp.call: the owner or the chief calls one tool directly, with no project and no grant.
type CallAsParams struct {
	MCP       string          `json:"mcp"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// RelayToolsParams and RelayCallParams are a pinned node's mcp.via.* for a session of project, sent to its chief.
type RelayToolsParams struct {
	Project string `json:"project"`
	ViaToolsParams
}

type RelayCallParams struct {
	Project string `json:"project"`
	ViaCallParams
}

func (s *Service) registerRemote(srv *serve.Server) {
	srv.Handle("mcp.run", s.run)
	srv.Handle("mcp.call", s.callAs)
	srv.Handle("mcp.relay.tools", s.relayTools)
	srv.Handle("mcp.relay.call", s.relayCall)
}

// guard refuses a registry or grant change on a node that takes its configuration from a chief.
func (s *Service) guard() error {
	if err := chiefpin.Guard(s.stateDir); err != nil {
		var managed *chiefpin.ManagedError
		if errors.As(err, &managed) {
			return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "run it on " + managed.Chief}
		}
		return registryErr(err)
	}
	return nil
}

// pinnedChief names the chief this node takes its configuration from.
func (s *Service) pinnedChief() (string, bool) {
	chief, ok, err := chiefpin.Pinned(s.stateDir)
	return chief, err == nil && ok
}

// entries are what this node runs: the chief's entries for it on a pinned node, else its own registry's
// entries that name no node.
func (s *Service) entries() ([]Entry, error) {
	if _, ok := s.pinnedChief(); ok {
		var out []Entry
		if raw := chiefpin.Held().MCPs; len(raw) > 0 {
			if err := json.Unmarshal(raw, &out); err != nil {
				return nil, fmt.Errorf("the chief's MCP entries: %w", err)
			}
		}
		return out, nil
	}
	f, err := Load(s.stateDir)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(f.MCPs, func(e Entry) bool { return e.Node != "" }), nil
}

// Reconcile makes the supervisor run exactly the entries this node runs.
func (s *Service) Reconcile() {
	s.recMu.Lock()
	defer s.recMu.Unlock()
	want, err := s.entries()
	if err != nil {
		s.logLine("error", "mcp reconcile", err)
		return
	}
	s.sup.mu.Lock()
	var stale []string
	for name, sv := range s.sup.servers {
		i := slices.IndexFunc(want, func(e Entry) bool { return e.Name == name })
		if i < 0 || !reflect.DeepEqual(want[i], sv.entry) {
			stale = append(stale, name)
		}
	}
	s.sup.mu.Unlock()
	for _, name := range stale {
		s.sup.Stop(name)
	}
	for _, e := range want {
		s.sup.Start(e)
	}
	if len(want) > 0 && s.lis != nil {
		s.lis.arm()
	}
}

// remoteEntry is the chief's registry entry of name when another node runs it.
func (s *Service) remoteEntry(name string) (Entry, bool) {
	if _, ok := s.pinnedChief(); ok {
		return Entry{}, false
	}
	f, err := Load(s.stateDir)
	if err != nil {
		return Entry{}, false
	}
	i := slices.IndexFunc(f.MCPs, func(e Entry) bool { return e.Name == name && e.Node != "" })
	if i < 0 {
		return Entry{}, false
	}
	return f.MCPs[i], true
}

func (s *Service) dial(ctx context.Context, node string) (*client.Conn, error) {
	if s.Dial == nil {
		return nil, errors.New("this node has no network")
	}
	return s.Dial(ctx, node)
}

// remoteStatus asks the entry's node for its state; a node that does not answer reads down.
func (s *Service) remoteStatus(ctx context.Context, e Entry) Status {
	down := func(err error) Status {
		st := e.status(StateDown)
		st.Error = fmt.Sprintf("node %s: %v", e.Node, err)
		return st
	}
	ctx, cancel := context.WithTimeout(ctx, s.via.list)
	defer cancel()
	conn, err := s.dial(ctx, e.Node)
	if err != nil {
		return down(err)
	}
	defer conn.Close()
	var res LsResult
	if err := conn.Call(ctx, "mcp.ls", struct{}{}, &res); err != nil {
		return down(err)
	}
	for _, st := range res.MCPs {
		if st.Name == e.Name {
			st.Node = e.Node
			return st
		}
	}
	st := e.status(StateDown)
	st.Error = "starting on " + e.Node
	return st
}

// status is an MCP's state wherever it runs; false when no node runs it.
func (s *Service) status(ctx context.Context, name string) (Status, bool) {
	if e, ok := s.remoteEntry(name); ok {
		return s.remoteStatus(ctx, e), true
	}
	return s.sup.Status(name)
}

// exec calls a tool where the MCP runs: here, or on its node through mcp.run.
func (s *Service) exec(ctx context.Context, name, tool string, args json.RawMessage, meta map[string][]string) (json.RawMessage, error) {
	e, ok := s.remoteEntry(name)
	if !ok {
		return s.sup.Call(ctx, name, tool, args, meta)
	}
	ctx, cancel := context.WithTimeout(ctx, s.via.call)
	defer cancel()
	conn, err := s.dial(ctx, e.Node)
	if err != nil {
		return nil, fmt.Errorf("node %s: %w", e.Node, err)
	}
	defer conn.Close()
	var res json.RawMessage
	if err := conn.Call(ctx, "mcp.run", RunParams{MCP: name, Tool: tool, Arguments: args, Meta: meta}, &res); err != nil {
		return nil, fmt.Errorf("node %s: %w", e.Node, err)
	}
	return res, nil
}

func (s *Service) run(ctx context.Context, req serve.Request) (any, error) {
	var p RunParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.MCP == "" || p.Tool == "" {
		return nil, badParams(`mcp.run params are {"mcp", "tool", "arguments", "meta"}`)
	}
	args := p.Arguments
	if string(args) == "null" {
		args = nil
	}
	res, err := s.sup.Call(ctx, p.MCP, p.Tool, args, p.Meta)
	if err != nil {
		return nil, callErr(err)
	}
	return res, nil
}

func (s *Service) callAs(ctx context.Context, req serve.Request) (any, error) {
	var p CallAsParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.MCP == "" || p.Tool == "" {
		return nil, badParams(`mcp.call params are {"mcp", "tool", "arguments"}`)
	}
	if err := localDoor(req.Caller, "mcp.call"); err != nil {
		return nil, err
	}
	if err := s.guard(); err != nil {
		return nil, err
	}
	if err := Record(s.stateDir, RecordEntry{Kind: KindCall, MCP: p.MCP, Tool: p.Tool, Outcome: OutcomeOK, Who: callerWho(req.Caller)}); err != nil {
		return nil, recordFailed(err)
	}
	res, err := s.exec(ctx, p.MCP, p.Tool, p.Arguments, nil)
	if err != nil {
		return nil, callErr(err)
	}
	return res, nil
}

// relayProject is the project a pinned node's relay acts for, once the chief sees that the project reaches it.
func (s *Service) relayProject(req serve.Request, project string) error {
	if project == "" || s.ProjectReaches == nil || !s.ProjectReaches(project, req.Caller.Device) {
		return &protocol.Error{Code: protocol.CodeForbidden, Message: fmt.Sprintf("unauthorized: project %q does not reach %s", project, req.Caller.Device)}
	}
	return nil
}

func (s *Service) relayTools(_ context.Context, req serve.Request) (any, error) {
	var p RelayToolsParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, badParams(`mcp.relay.tools params are {"project", "mcp"}`)
	}
	if err := s.relayProject(req, p.Project); err != nil {
		return nil, err
	}
	return s.tools(ToolsParams{MCP: p.MCP}, p.Project)
}

func (s *Service) relayCall(ctx context.Context, req serve.Request) (any, error) {
	var p RelayCallParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.MCP == "" || p.Tool == "" {
		return nil, badParams(`mcp.relay.call params are {"project", "mcp", "tool", "arguments"}`)
	}
	if err := s.relayProject(req, p.Project); err != nil {
		return nil, err
	}
	return s.call(ctx, CallParams{MCP: p.MCP, Tool: p.Tool, Arguments: p.Arguments}, p.Project)
}

// relay sends a session's list or call to the node that answers for it: the chief, which checks and records it, or
// the node that made this container.
func (s *Service) relay(ctx context.Context, node, method string, params any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, s.via.dial+s.via.list+s.via.call)
	defer cancel()
	conn, err := s.dial(ctx, node)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("cannot reach the node %s: %v", node, err)}
	}
	defer conn.Close()
	var res json.RawMessage
	if err := conn.Call(ctx, method, params, &res); err != nil {
		return nil, err
	}
	return res, nil
}
