// Package fleet serves a node's configuration to the nodes pinned to it, and keeps a pinned node's copy
// of its chief's configuration in memory.
package fleet

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mcp"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/software"
	"barelyworkingcode/operator/internal/template"
	"barelyworkingcode/operator/internal/workers"
)

// alwaysSent are the stored names a node gets whether or not the configuration binds them.
var alwaysSent = []string{"tailscale-oauth", "pushover-token", "pushover-user"}

// neverSent are chief-only secrets that never leave the chief, even when a configuration binds them.
var neverSent = []string{"tailscale-oauth-chief"}

type hostRow struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// build is the bundle of this node's own configuration for the node named caller (its device without the op-
// prefix). The tools are the local row's, then those of the node or container row whose tailnet name is caller;
// a row tool replaces the local one of its name. The host secret bindings are
// the local row's, then the row's, a row binding replacing the local one of its name; their values travel in secrets. Its rev is the hash of the rest, secrets included, so a changed
// value reaches the nodes too.
func build(stateDir string, store secret.Store, caller string) (*chiefpin.Bundle, error) {
	hf, err := hosts.Load(stateDir)
	if err != nil {
		return nil, err
	}
	local, _ := hf.Find(hosts.Local)
	var isolation *hosts.Isolation
	tools, bindings := orEmpty(local.Tools), orEmpty(local.Secrets)
	if caller != "" {
		for _, h := range hf.Hosts {
			if (h.Kind == hosts.KindNode || h.Kind == hosts.KindContainer) && h.TailnetName() == caller {
				tools = mergeByName(tools, h.Tools, func(t hosts.Tool) string { return t.Name })
				bindings = mergeByName(bindings, h.Secrets, func(b hosts.SecretBinding) string { return b.Name })
				isolation = h.Isolation
				break
			}
		}
	}
	rows := make([]hostRow, 0, len(hf.Hosts))
	for _, h := range hf.Hosts {
		rows = append(rows, hostRow{Name: h.Name, Kind: h.Kind})
	}
	pf, err := project.Load(stateDir)
	if err != nil {
		return nil, err
	}
	filtered := projectsForCaller(pf.Projects, caller)
	templates, err := loadTemplates(stateDir)
	if err != nil {
		return nil, err
	}
	b := &chiefpin.Bundle{}
	for _, f := range []struct {
		to *json.RawMessage
		v  any
	}{{&b.Tools, tools}, {&b.HostSecrets, bindings}, {&b.Hosts, rows}, {&b.Projects, filtered}, {&b.Templates, templates}} {
		if *f.to, err = json.Marshal(f.v); err != nil {
			return nil, err
		}
	}
	if b.Software, err = rawFile(software.UserPath(stateDir)); err != nil {
		return nil, err
	}
	if isolation != nil {
		if b.Isolation, err = json.Marshal(isolation); err != nil {
			return nil, err
		}
	}
	if ws, err := workers.ReadSetting(stateDir); err != nil {
		return nil, err
	} else {
		b.WorkerTemplate = ws.Template
	}
	if b.Secrets, err = secretsFor(store, bindings, tools, filtered); err != nil {
		return nil, err
	}
	if b.MCPs, b.MCPGrants, err = mcpFor(stateDir, caller, filtered); err != nil {
		return nil, err
	}
	sum, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(sum)
	b.Rev = hex.EncodeToString(h[:])
	return b, nil
}

// mergeByName is base with each item of row in place of the one of its name, and the new ones after.
func mergeByName[T any](base, row []T, name func(T) string) []T {
	out := slices.Clone(base)
	for _, t := range row {
		if i := slices.IndexFunc(out, func(x T) bool { return name(x) == name(t) }); i >= 0 {
			out[i] = t
		} else {
			out = append(out, t)
		}
	}
	return out
}

func projectsForCaller(projects []project.Project, caller string) []project.Project {
	out := make([]project.Project, 0, len(projects))
	for _, p := range projects {
		switch p.Scope {
		case project.ScopeGlobal:
			if caller != "" && slices.Contains(p.Nodes, caller) {
				out = append(out, p)
			}
		case project.ScopeLocal:
			if caller != "" && p.Node == caller {
				out = append(out, p)
			}
		default:
			if p.Node == "" || (caller != "" && p.Node == caller) {
				out = append(out, p)
			}
		}
	}
	return out
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func loadTemplates(stateDir string) ([]template.Template, error) {
	names, err := template.List(stateDir)
	if err != nil {
		return nil, err
	}
	all := make([]template.Template, 0, len(names))
	for _, n := range names {
		t, err := template.Load(stateDir, n)
		if err != nil {
			return nil, err
		}
		all = append(all, t)
	}
	return all, nil
}

// rawFile is the file's JSON as it is, or null when there is none.
func rawFile(path string) (json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return json.RawMessage("null"), nil
	}
	if err != nil {
		return nil, err
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("%s is not valid JSON", path)
	}
	return json.RawMessage(slices.Clone(data)), nil
}

// secretsFor holds the stored values of the names this configuration binds, and of alwaysSent, excluding
// neverSent. A name that is not stored is left out: the launch that needs it says so.
func secretsFor(store secret.Store, bindings []hosts.SecretBinding, tools []hosts.Tool, projects []project.Project) ([]chiefpin.Secret, error) {
	names := map[string]bool{}
	for _, n := range alwaysSent {
		names[n] = true
	}
	for _, b := range bindings {
		names[b.Name] = true
	}
	for _, p := range projects {
		for _, b := range p.Bindings {
			names[b.Secret] = true
		}
		for _, c := range p.Configs {
			for _, s := range c.Secrets {
				names[s.Secret] = true
			}
		}
	}
	for _, t := range tools {
		for _, c := range t.Configs {
			for _, s := range c.Secrets {
				names[s.Secret] = true
			}
		}
	}
	for _, n := range neverSent {
		delete(names, n)
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	slices.Sort(sorted)
	out := []chiefpin.Secret{}
	for _, n := range sorted {
		v, err := store.Get(n)
		if errors.Is(err, secret.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("secret %s: %w", n, err)
		}
		out = append(out, chiefpin.Secret{Name: n, Value: v})
	}
	return out, nil
}

// resolveTools keeps each tool at the chief's path when it is executable here, else at the one on this
// node's PATH. A tool that resolves nowhere is dropped; its name is in dropped.
func resolveTools(raw json.RawMessage) (resolved json.RawMessage, dropped []string, err error) {
	var tools []hosts.Tool
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &tools); err != nil {
			return nil, nil, fmt.Errorf("the chief's tools: %w", err)
		}
	}
	kept := make([]hosts.Tool, 0, len(tools))
	for _, t := range tools {
		if executable(t.Path) {
			kept = append(kept, t)
			continue
		}
		if p, err := exec.LookPath(filepath.Base(t.Path)); err == nil {
			t.Path = p
			kept = append(kept, t)
			continue
		}
		dropped = append(dropped, t.Name)
	}
	resolved, err = json.Marshal(kept)
	return resolved, dropped, err
}

func executable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
}

// mcpFor is the chief's MCP entries that the node called caller runs, and the MCPs each of its projects may use.
func mcpFor(stateDir, caller string, projects []project.Project) (json.RawMessage, map[string][]string, error) {
	f, err := mcp.Load(stateDir)
	if err != nil {
		return nil, nil, err
	}
	var runs []mcp.Entry
	for _, e := range f.MCPs {
		if caller != "" && e.Node == caller {
			runs = append(runs, e)
		}
	}
	var raw json.RawMessage
	if len(runs) > 0 {
		if raw, err = json.Marshal(runs); err != nil {
			return nil, nil, err
		}
	}
	var grants map[string][]string
	for _, p := range projects {
		names, err := mcp.GrantedMCPs(stateDir, p.Name)
		if err != nil {
			return nil, nil, err
		}
		if len(names) > 0 {
			if grants == nil {
				grants = map[string][]string{}
			}
			grants[p.Name] = names
		}
	}
	return raw, grants, nil
}

// ProjectReaches reports whether this node's configuration sends the project to the node called node.
func ProjectReaches(stateDir, name, node string) bool {
	pf, err := project.Load(stateDir)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(projectsForCaller(pf.Projects, node), func(p project.Project) bool { return p.Name == name })
}
