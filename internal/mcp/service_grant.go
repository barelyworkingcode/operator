package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// Wire shapes of the grant methods. No result but PutResult.Credential and RotateResult.Credential holds a
// credential, and those only on the call that minted it.

type GrantPutParams struct {
	Project string              `json:"project"`
	MCP     string              `json:"mcp"`
	Tools   []string            `json:"tools,omitempty"`  // nil = every published tool; non-empty = exact subset
	Access  string              `json:"access,omitempty"` // "write" (default) or "read"
	Context map[string][]string `json:"context,omitempty"`
}

func decodeGrantContext(raw json.RawMessage) (map[string][]string, error) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	// Decoding into a map directly would silently replace a duplicate key.
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, badParams("context must be an object of string lists")
	}
	c := make(map[string][]string)
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return nil, badParams("context must be an object of string lists")
		}
		if _, exists := c[key]; exists {
			return nil, badParams("context keys must be unique")
		}
		var values []string
		if err := d.Decode(&values); err != nil {
			return nil, badParams("context must be an object of string lists")
		}
		c[key] = values
	}
	return c, nil
}

type GrantPutResult struct {
	Project    string `json:"project"`
	MCP        string `json:"mcp"`
	Before     []Rule `json:"before"`
	After      []Rule `json:"after"`
	Credential string `json:"credential,omitempty"` // set only when this grant minted the project's credential
}

type GrantRmParams struct {
	Project string `json:"project"`
	MCP     string `json:"mcp"`
}

type GrantRmResult struct {
	Project string `json:"project"`
	MCP     string `json:"mcp"`
	Before  []Rule `json:"before"`
	After   []Rule `json:"after"`
}

type GrantLsParams struct {
	Project string `json:"project"`
}

type GrantLsResult struct {
	Project string `json:"project"`
	Rules   []Rule `json:"rules"`
}

type RotateParams struct {
	Project string `json:"project"`
}

type RotateResult struct {
	Project    string `json:"project"`
	Credential string `json:"credential"`
}

// ToolsParams and CallParams are the local door of the check. The project comes from the credential:
// a "project" field in the request is not read.
type ToolsParams struct {
	Credential string `json:"credential"`
	MCP        string `json:"mcp,omitempty"` // one MCP only; every granted MCP when empty
}

type GrantedTools struct {
	Name  string            `json:"name"`
	Tools []json.RawMessage `json:"tools"`
}

type ToolsResult struct {
	MCPs []GrantedTools `json:"mcps"`
}

type CallParams struct {
	Credential string          `json:"credential"`
	MCP        string          `json:"mcp"`
	Tool       string          `json:"tool"`
	Arguments  json.RawMessage `json:"arguments,omitempty"`
}

func callerWho(c protocol.Caller) string {
	return strings.TrimSpace(c.Role + " " + c.Session)
}

func grantErr(err error) error {
	switch {
	case errors.Is(err, ErrNoCredential):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error(), Hint: "grant the project an MCP first: op project grant add <project> <mcp>"}
	case errors.Is(err, ErrDown):
		return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "a down MCP has no tool list to grant; run: op mcp ls"}
	}
	return registryErr(err)
}

func recordFailed(err error) error {
	return &protocol.Error{Code: protocol.CodeFailed, Message: "the record cannot be written, so nothing was done: " + err.Error(),
		Hint: "check the disk and the permissions of the node's state folder"}
}

func (s *Service) projectKnown(name string) error {
	if name == "" {
		return badParams(`params need a "project"`)
	}
	if s.ProjectExists == nil || !s.ProjectExists(name) {
		return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("project %q is unknown", name), Hint: "run: op project ls"}
	}
	return nil
}

func (s *Service) grantPut(ctx context.Context, req serve.Request) (any, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	var wire struct {
		GrantPutParams
		Tools   json.RawMessage `json:"tools"`
		Context json.RawMessage `json:"context"`
	}
	if err := json.Unmarshal(req.Params, &wire); err != nil || wire.MCP == "" {
		return nil, badParams(`grant.put params are {"project": "<project>", "mcp": "<mcp>", "tools": ["<name>"], "access": "write|read", "context": {"<key>": ["<value>"]}}`)
	}
	p := wire.GrantPutParams
	if len(wire.Tools) != 0 {
		if isJSONNull(wire.Tools) {
			return nil, badParams("tools must be a non-empty list of tool names")
		}
		var requested []string
		if err := json.Unmarshal(wire.Tools, &requested); err != nil {
			return nil, badParams("tools must be a non-empty list of tool names")
		}
		if len(requested) == 0 {
			return nil, badParams("tools must not be empty")
		}
		seen := make(map[string]struct{}, len(requested))
		for _, name := range requested {
			if name == "" {
				return nil, badParams("tool names must not be empty")
			}
			if _, dup := seen[name]; dup {
				return nil, badParams(fmt.Sprintf("duplicate tool %q", name))
			}
			seen[name] = struct{}{}
		}
		p.Tools = requested
	}
	scope, err := decodeGrantContext(wire.Context)
	if err != nil {
		return nil, err
	}
	if err := ValidContext(scope); err != nil {
		return nil, badParams(err.Error())
	}
	p.Context = scope
	if p.Access == "" {
		p.Access = AccessWrite
	}
	if p.Access != AccessWrite && p.Access != AccessRead {
		return nil, badParams(`access is "write" or "read"`)
	}
	if err := s.projectKnown(p.Project); err != nil {
		return nil, err
	}
	// s.mu keeps mcp.rm from running between the check that the MCP exists and the rule that names it.
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := Load(s.stateDir)
	if err != nil {
		return nil, registryErr(err)
	}
	registered := false
	for _, e := range f.MCPs {
		registered = registered || e.Name == p.MCP
	}
	if !registered {
		return nil, registryErr(fmt.Errorf("mcp %q: %w", p.MCP, ErrNotFound))
	}
	st, ok := s.status(ctx, p.MCP)
	if !ok || st.State != StateReady {
		return nil, grantErr(fmt.Errorf("mcp %q: %w", p.MCP, ErrDown))
	}
	if err := st.Schema.ValidateGrant(p.MCP, p.Context); err != nil {
		return nil, badParams(err.Error())
	}
	published := ToolNames(st.Tools)
	tools := published
	if p.Tools != nil {
		for _, name := range p.Tools {
			if !slices.Contains(published, name) {
				return nil, badParams(fmt.Sprintf("mcp %q publishes no tool %q", p.MCP, name))
			}
		}
		tools = p.Tools
	}
	// A widening is written to the record first: if the record fails, nothing was granted.
	rec := RecordEntry{Kind: KindGrant, Project: p.Project, MCP: p.MCP, Reason: fmt.Sprintf("access %s, %d tools", p.Access, len(tools)),
		Who: callerWho(req.Caller)}
	if len(p.Context) != 0 {
		rec.Reason += ", context keys " + strings.Join(slices.Sorted(maps.Keys(p.Context)), ",")
	}
	if err := Record(s.stateDir, rec); err != nil {
		return nil, recordFailed(err)
	}
	ch, err := Grant(s.stateDir, p.Project, p.MCP, tools, p.Access, p.Context)
	if err != nil {
		return nil, grantErr(err)
	}
	chiefpin.Changed()
	s.logLine("info", fmt.Sprintf("grant %s to project %s (%s)", p.MCP, p.Project, p.Access), nil)
	return GrantPutResult{Project: p.Project, MCP: p.MCP, Before: ch.Before, After: ch.After, Credential: ch.Credential}, nil
}

func (s *Service) grantRm(_ context.Context, req serve.Request) (any, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	var p GrantRmParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Project == "" || p.MCP == "" {
		return nil, badParams(`grant.rm params are {"project": "<project>", "mcp": "<mcp>"}`)
	}
	s.mu.Lock()
	ch, err := Revoke(s.stateDir, p.Project, p.MCP)
	s.mu.Unlock()
	if err != nil {
		return nil, grantErr(err)
	}
	// A narrowing is never held back by the record: the rule is gone, and a record that fails is logged.
	if err := Record(s.stateDir, RecordEntry{Kind: KindRevoke, Project: p.Project, MCP: p.MCP, Who: callerWho(req.Caller)}); err != nil {
		s.logLine("error", "record revoke", err)
	}
	s.closeConns(p.Project)
	chiefpin.Changed()
	s.logLine("info", fmt.Sprintf("revoke %s from project %s", p.MCP, p.Project), nil)
	return GrantRmResult{Project: p.Project, MCP: p.MCP, Before: ch.Before, After: ch.After}, nil
}

func (s *Service) grantLs(_ context.Context, req serve.Request) (any, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	var p GrantLsParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Project == "" {
		return nil, badParams(`grant.ls params are {"project": "<project>"}`)
	}
	rules, err := Grants(s.stateDir, p.Project)
	if err != nil {
		return nil, grantErr(err)
	}
	return GrantLsResult{Project: p.Project, Rules: rules}, nil
}

func (s *Service) credentialRotate(_ context.Context, req serve.Request) (any, error) {
	if err := s.guard(); err != nil {
		return nil, err
	}
	var p RotateParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, badParams(`credential.rotate params are {"project": "<project>"}`)
	}
	if err := s.projectKnown(p.Project); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := Record(s.stateDir, RecordEntry{Kind: KindRotate, Project: p.Project, Who: callerWho(req.Caller)}); err != nil {
		return nil, recordFailed(err)
	}
	cred, err := Rotate(s.stateDir, p.Project)
	if err != nil {
		return nil, grantErr(err)
	}
	s.closeConns(p.Project)
	s.logLine("info", "rotate the credential of project "+p.Project, nil)
	return RotateResult{Project: p.Project, Credential: cred}, nil
}

// localDoor refuses a tailnet caller. The tailnet listener calls Service.Tools and Service.Call directly,
// so no tailnet request reaches the handlers that use it.
func localDoor(c protocol.Caller, verb string) error {
	if c.Carrier == protocol.CarrierTailnet {
		return &protocol.Error{Code: protocol.CodeForbidden, Message: verb + " is not served over the tailnet this way", Hint: "a project agent reaches its MCPs through its node"}
	}
	return nil
}

func unauthorized() error {
	return &protocol.Error{Code: protocol.CodeForbidden, Message: "unauthorized: the credential is not known", Hint: "the project's credential is shown once; rotate it: op project rotate <project>"}
}

func denied(reason string) error {
	return &protocol.Error{Code: protocol.CodeForbidden, Message: "denied: " + reason, Hint: "the owner grants an MCP to a project: op project grant add <project> <mcp>"}
}

// Tools lists the tools of the granted MCPs that the project's rules let it call. The project is the one
// the credential names.
func (s *Service) Tools(_ context.Context, p ToolsParams) (ToolsResult, error) {
	return s.tools(p, "")
}

func (s *Service) resolveGrants(project, cred string, unauth RecordEntry) (string, []Rule, error) {
	if project == "" {
		var ok bool
		project, ok = Resolve(s.stateDir, cred)
		if !ok {
			return "", nil, s.refuse(unauth, unauthorized())
		}
	}
	rules, err := Grants(s.stateDir, project)
	if err != nil {
		return "", nil, grantErr(err)
	}
	return project, rules, nil
}

func (s *Service) tools(p ToolsParams, project string) (ToolsResult, error) {
	gate.RLock()
	defer gate.RUnlock()
	project, rules, err := s.resolveGrants(project, p.Credential, RecordEntry{Kind: KindList, Outcome: OutcomeUnauthorized})
	if err != nil {
		return ToolsResult{}, err
	}
	out := ToolsResult{MCPs: []GrantedTools{}}
	if p.MCP != "" {
		if !slices.ContainsFunc(rules, func(r Rule) bool { return r.MCP == p.MCP }) {
			return ToolsResult{}, s.refuse(RecordEntry{Kind: KindList, Project: project, MCP: p.MCP, Outcome: OutcomeDenied, Reason: ReasonNotGranted}, denied(ReasonNotGranted))
		}
	}
	for _, r := range rules {
		if p.MCP != "" && r.MCP != p.MCP {
			continue
		}
		g := GrantedTools{Name: r.MCP, Tools: []json.RawMessage{}}
		if st, ok := s.status(context.Background(), r.MCP); ok && st.State == StateReady {
			for _, t := range st.Tools {
				if Check(rules, r.MCP, toolName(t), t, st.Schema) == "" {
					g.Tools = append(g.Tools, t)
				}
			}
		}
		out.MCPs = append(out.MCPs, g)
	}
	if err := Record(s.stateDir, RecordEntry{Kind: KindList, Project: project, MCP: p.MCP, Outcome: OutcomeOK}); err != nil {
		return ToolsResult{}, recordFailed(err)
	}
	return out, nil
}

// Call runs one tool for the project the credential names. The outcome must be recorded before the tool runs.
func (s *Service) Call(ctx context.Context, p CallParams) (json.RawMessage, error) {
	return s.call(ctx, p, "")
}

func (s *Service) call(ctx context.Context, p CallParams, project string) (json.RawMessage, error) {
	meta, err := s.admit(p, project)
	if err != nil {
		return nil, err
	}
	args := p.Arguments
	if string(args) == "null" {
		args = nil
	}
	res, err := s.exec(ctx, p.MCP, p.Tool, args, meta)
	if err != nil {
		return nil, callErr(err)
	}
	return res, nil
}

func callErr(err error) error {
	var rpc *RPCError
	var pe *protocol.Error
	switch {
	case errors.As(err, &pe):
		return pe
	case errors.As(err, &rpc):
		return &protocol.Error{Code: protocol.CodeFailed, Message: rpc.Error()}
	case errors.Is(err, ErrNotFound):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error()}
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error()}
}

// admit is the check and its record. It holds the gate for reading, so a revoke that returned before the
// check started has its effect here, and one that starts after waits for the record.
func (s *Service) admit(p CallParams, project string) (map[string][]string, error) {
	gate.RLock()
	defer gate.RUnlock()
	project, rules, err := s.resolveGrants(project, p.Credential, RecordEntry{Kind: KindCall, MCP: p.MCP, Tool: p.Tool, Outcome: OutcomeUnauthorized})
	if err != nil {
		return nil, err
	}
	st, ok := s.status(context.Background(), p.MCP)
	i := slices.IndexFunc(rules, func(r Rule) bool { return r.MCP == p.MCP })
	if i >= 0 && slices.Contains(rules[i].Tools, p.Tool) {
		if !ok {
			err := &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Errorf("mcp %q: %w", p.MCP, ErrNotFound).Error()}
			return nil, s.refuse(RecordEntry{Kind: KindCall, Project: project, MCP: p.MCP, Tool: p.Tool, Outcome: OutcomeDenied, Reason: ErrNotFound.Error()}, err)
		}
		if st.State != StateReady {
			err := &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Errorf("mcp %q: %w", p.MCP, ErrDown).Error()}
			return nil, s.refuse(RecordEntry{Kind: KindCall, Project: project, MCP: p.MCP, Tool: p.Tool, Outcome: OutcomeDenied, Reason: ErrDown.Error()}, err)
		}
	}
	var published json.RawMessage
	if ok {
		published = findTool(st.Tools, p.Tool)
	}
	if reason := Check(rules, p.MCP, p.Tool, published, st.Schema); reason != "" {
		return nil, s.refuse(RecordEntry{Kind: KindCall, Project: project, MCP: p.MCP, Tool: p.Tool, Outcome: OutcomeDenied, Reason: reason}, denied(reason))
	}
	if err := Record(s.stateDir, RecordEntry{Kind: KindCall, Project: project, MCP: p.MCP, Tool: p.Tool, Outcome: OutcomeOK}); err != nil {
		return nil, recordFailed(err)
	}
	return rules[i].Context, nil
}

// refuse records a refusal and returns the refusal. A record that fails changes nothing for the caller:
// the call is refused either way, and the failure is logged.
func (s *Service) refuse(e RecordEntry, refusal error) error {
	if err := Record(s.stateDir, e); err != nil {
		s.logLine("error", "record "+e.Outcome, err)
	}
	return refusal
}
