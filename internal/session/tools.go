package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/chiefdir"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/tools"
)

type ToolBrief struct {
	Name        string            `json:"name"`
	Adapter     string            `json:"adapter"`
	Terminal    bool              `json:"terminal"`
	Builtin     bool              `json:"builtin,omitempty"`
	Dir         string            `json:"dir,omitempty"`
	Status      string            `json:"status"`
	Configs     []ConfigBrief     `json:"configs,omitempty"`
	Default     string            `json:"default,omitempty"`
	Credentials []CredentialBrief `json:"credentials,omitempty"`
}

// CredentialBrief is one credential slot an adapter declares.
type CredentialBrief struct {
	Name        string `json:"name"`
	Form        string `json:"form"`
	Refreshable bool   `json:"refreshable"`
}

// ConfigBrief carries a configuration name, bound secret names and plain configuration files.
type ConfigBrief struct {
	Files   []hosts.ConfigFile `json:"files,omitempty"`
	Name    string             `json:"name"`
	Secrets []string           `json:"secrets"`
}

const (
	StatusInstalled = "installed"
	StatusBuiltin   = "builtin"
	StatusMissing   = "missing"
)

type ToolsResult struct {
	Home  string      `json:"home"`
	Start string      `json:"start,omitempty"` // the folder a new session starts in when its tool has none: the last used folder, else ~/chief
	Tools []ToolBrief `json:"tools"`
}

// tools lists this node's own recorded tools, each with its configuration and secret names and its
// status, without path, args or env, and its home folder. A built-in name with no record is listed
// as missing. It is not a worker method.
func (m *Manager) tools(_ context.Context, _ serve.Request) (any, error) {
	file, err := hosts.Load(filepath.Dir(m.root))
	if err != nil {
		return nil, failed(err)
	}
	res := ToolsResult{Tools: []ToolBrief{{Name: "shell", Adapter: "terminal", Terminal: true, Builtin: true, Status: StatusBuiltin}}}
	if home, err := os.UserHomeDir(); err == nil {
		res.Home = home
		res.Start = m.startFolder(home)
	}
	if h, ok := file.Find(hosts.Local); ok {
		for _, t := range h.Tools {
			if t.Name == "shell" {
				continue
			}
			b := ToolBrief{Name: t.Name, Adapter: t.Adapter, Dir: t.Dir, Status: StatusInstalled, Default: t.Default}
			for _, c := range t.Configs {
				cb := ConfigBrief{Name: c.Name, Secrets: []string{}, Files: c.Files}
				for _, s := range c.Secrets {
					cb.Secrets = append(cb.Secrets, s.Secret)
				}
				b.Configs = append(b.Configs, cb)
			}
			if a, ok := adapter.Lookup(t.Adapter); ok {
				b.Terminal = adapter.IsTerminal(a)
				b.Credentials = CredentialBriefsOf(t.Adapter)
			}
			res.Tools = append(res.Tools, b)
		}
	}
	for _, k := range tools.Known() {
		if k.AdapterOnly || k.Name == "shell" {
			continue
		}
		if !slices.ContainsFunc(res.Tools, func(b ToolBrief) bool { return b.Name == k.Name }) {
			res.Tools = append(res.Tools, ToolBrief{Name: k.Name, Adapter: k.Adapter, Status: StatusMissing})
		}
	}
	return res, nil
}

// startFolder is the newest session folder that still exists and is not home, else ~/chief. Home
// is never offered: a tool started there asks macOS for Desktop, Photos and Documents.
func (m *Manager) startFolder(home string) string {
	fallback := chiefdir.DefaultDir(home)
	recs, err := m.List()
	if err != nil {
		return fallback
	}
	var best string
	var at time.Time
	for _, r := range recs {
		meta := r.Meta()
		if meta.Dir == "" || filepath.Clean(meta.Dir) == filepath.Clean(home) || !meta.CreatedAt.After(at) {
			continue
		}
		if st, err := os.Stat(meta.Dir); err != nil || !st.IsDir() {
			continue
		}
		best, at = meta.Dir, meta.CreatedAt
	}
	if best == "" {
		return fallback
	}
	return best
}

// overlayNote is what a pinned node tells the chief that edited its copy.
func overlayNote(stateDir string) string {
	return fmt.Sprintf("applied to %s's copy until it restarts; record it on the chief to keep it", nodeNameAt(stateDir))
}

// viaChief is true when a pinned node takes the call from its chief: the edit goes to the in-memory copy,
// never to disk and never through the pin's guard.
func (m *Manager) viaChief(req serve.Request) bool {
	return fromPinnedChief(filepath.Dir(m.root), req.Caller)
}

// noted is the note of an edit applied to the copy; it is logged at info.
func (m *Manager) noted(req serve.Request, method string) string {
	note := overlayNote(filepath.Dir(m.root))
	m.log("", method, "info", note, req.Trace, nil)
	return note
}

type ToolConfigPutParams struct {
	Host    string           `json:"host,omitempty"`    // rejected: tools are global
	Project string           `json:"project,omitempty"` // optional project name for a project-specific configuration
	Tool    string           `json:"tool"`
	Config  hosts.ToolConfig `json:"config"`
	Default bool             `json:"default"`
}

type ToolConfigParams struct {
	Host    string `json:"host,omitempty"`    // rejected: tools are global
	Project string `json:"project,omitempty"` // optional project name for tool.config.rm
	Tool    string `json:"tool"`
	Config  string `json:"config"`
}

type ToolConfigResult struct {
	Tool    string `json:"tool"`
	Project string `json:"project,omitempty"`
	Config  string `json:"config,omitempty"`
	Updated *bool  `json:"updated,omitempty"`
	Removed string `json:"removed,omitempty"`
	Default string `json:"default"`
	Note    string `json:"note,omitempty"`
}

func configError(err error, tool string) error {
	if errors.Is(err, hosts.ErrNotFound) {
		return &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error(), Hint: "op tool add local " + tool + "; op tool ls local"}
	}
	var managed *chiefpin.ManagedError
	if errors.As(err, &managed) {
		return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "run it on " + managed.Chief}
	}
	return &protocol.Error{Code: protocol.CodeBadParams, Message: err.Error()}
}

func (m *Manager) toolConfigPut(_ context.Context, req serve.Request) (any, error) {
	var p ToolConfigPutParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, badParams("invalid tool.config.put params")
	}
	if p.Host != "" {
		return nil, badParams("tools are global; host is not taken")
	}
	if p.Tool == "shell" {
		return nil, badParams("shell is built in")
	}
	if err := ValidName(p.Tool); err != nil {
		return nil, badParams("invalid tool name: %v", err)
	}
	state := filepath.Dir(m.root)
	if p.Project != "" {
		if p.Default {
			return nil, badParams("--default cannot be combined with project")
		}
		return m.projectConfigPut(req, state, p)
	}
	updated, err := hosts.PutConfig(state, hosts.Local, p.Tool, p.Config, p.Default)
	if err != nil {
		return nil, configError(err, p.Tool)
	}
	file, err := hosts.Load(state)
	if err != nil {
		return nil, failed(err)
	}
	def := ""
	if h, ok := file.Find(hosts.Local); ok {
		for _, t := range h.Tools {
			if t.Name == p.Tool {
				def = t.Default
			}
		}
	}
	return ToolConfigResult{Tool: p.Tool, Config: p.Config.Name, Updated: &updated, Default: def}, nil
}

func (m *Manager) toolConfigChange(req serve.Request, remove bool) (any, error) {
	var p ToolConfigParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, badParams("invalid tool configuration params")
	}
	if p.Host != "" {
		return nil, badParams("tools are global; host is not taken")
	}
	if p.Tool == "shell" {
		return nil, badParams("shell is built in")
	}
	for _, name := range []string{p.Tool, p.Config} {
		if err := ValidName(name); err != nil {
			return nil, badParams("invalid name: %v", err)
		}
	}
	state := filepath.Dir(m.root)
	if p.Project != "" {
		if !remove {
			return nil, badParams("tool.config.default takes no project")
		}
		return m.projectConfigRm(req, state, p)
	}
	var err error
	switch {
	case remove:
		err = hosts.RemoveConfig(state, hosts.Local, p.Tool, p.Config)
	default:
		err = hosts.SetDefault(state, hosts.Local, p.Tool, p.Config)
	}
	if err != nil {
		return nil, configError(err, p.Tool)
	}
	rec, err := m.recordedTool(p.Tool, "")
	if err != nil {
		return nil, err
	}
	res := ToolConfigResult{Tool: p.Tool, Default: rec.Default}
	if remove {
		res.Removed = p.Config
	}
	return res, nil
}

func (m *Manager) toolConfigRm(_ context.Context, req serve.Request) (any, error) {
	return m.toolConfigChange(req, true)
}
func (m *Manager) toolConfigDefault(_ context.Context, req serve.Request) (any, error) {
	return m.toolConfigChange(req, false)
}

func (m *Manager) projectConfigPut(req serve.Request, state string, p ToolConfigPutParams) (any, error) {
	if err := project.ValidName(p.Project); err != nil {
		return nil, badParams("invalid project name: %v", err)
	}
	if err := p.Config.Validate(); err != nil {
		return nil, badParams("%v", err)
	}
	pf, err := project.Load(state)
	if err != nil {
		return nil, projectErr(err)
	}
	proj, ok := pf.Find(p.Project)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("no project %q on this node", p.Project), Hint: "run: op project ls"}
	}
	if proj.Tool != p.Tool {
		return nil, badParams("project %q uses tool %q, not %q", proj.Name, proj.Tool, p.Tool)
	}
	updated := false
	if i := slices.IndexFunc(proj.Configs, func(c hosts.ToolConfig) bool { return c.Name == p.Config.Name }); i >= 0 {
		proj.Configs[i], updated = p.Config, true
	} else {
		proj.Configs = append(proj.Configs, p.Config)
	}
	via := m.viaChief(req)
	if via {
		_, err = project.OverlayPut(proj, false)
	} else {
		_, err = project.Put(state, proj, false)
	}
	if err != nil {
		return nil, projectErr(err)
	}
	res := ToolConfigResult{Tool: p.Tool, Project: p.Project, Config: p.Config.Name, Updated: &updated}
	if via {
		res.Note = m.noted(req, "tool.config.put")
	}
	return res, nil
}

func (m *Manager) projectConfigRm(req serve.Request, state string, p ToolConfigParams) (any, error) {
	if err := project.ValidName(p.Project); err != nil {
		return nil, badParams("invalid project name: %v", err)
	}
	pf, err := project.Load(state)
	if err != nil {
		return nil, projectErr(err)
	}
	proj, ok := pf.Find(p.Project)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("no project %q on this node", p.Project), Hint: "run: op project ls"}
	}
	if proj.Tool != p.Tool {
		return nil, badParams("project %q uses tool %q, not %q", proj.Name, proj.Tool, p.Tool)
	}
	i := slices.IndexFunc(proj.Configs, func(c hosts.ToolConfig) bool { return c.Name == p.Config })
	if i < 0 {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("project %q has no configuration %s for tool %s", proj.Name, p.Config, p.Tool), Hint: "op project show " + proj.Name}
	}
	proj.Configs = append(proj.Configs[:i], proj.Configs[i+1:]...)
	via := m.viaChief(req)
	if via {
		_, err = project.OverlayPut(proj, false)
	} else {
		_, err = project.Put(state, proj, false)
	}
	if err != nil {
		return nil, projectErr(err)
	}
	res := ToolConfigResult{Tool: p.Tool, Project: p.Project, Removed: p.Config}
	if via {
		res.Note = m.noted(req, "tool.config.rm")
	}
	return res, nil
}

func configNotFound(tool, config, node string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("tool %s has no configuration %s on %s", tool, config, node), Hint: "op tool ls " + node}
}

// CredentialBriefsOf lists the credential slots of the named adapter; nil when it declares none.
func CredentialBriefsOf(adapterName string) []CredentialBrief {
	var out []CredentialBrief
	for _, s := range adapter.SlotsOf(adapterName) {
		out = append(out, CredentialBrief{Name: s.Name, Form: string(s.Form), Refreshable: s.Refreshable})
	}
	return out
}
