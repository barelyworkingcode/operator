// Package project keeps a node's named projects: a folder or Git source, a tool, and the names of the
// secrets the tool receives. The file holds names only, never a secret value.
package project

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mcp"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/tools"
)

const FileName = "projects.json"

// Default is the implicit project: no secrets, any folder. It is never stored.
const Default = "default"

const (
	ModeEphemeral  = "ephemeral"
	ModePersistent = "persistent"
)

// The isolation levels. An empty Isolation reads as standard.
const (
	IsolationStandard = "standard"
	IsolationVM       = "vm"
)

type Binding struct {
	Secret string `json:"secret"` // a name in the node's secret store
	Env    string `json:"env"`    // the variable the harness sees it in
}

const (
	ScopeGlobal = "global"
	ScopeLocal  = "local"
)

type Git struct {
	URL    string `json:"url"`
	Branch string `json:"branch,omitempty"`
}

type Project struct {
	Name         string             `json:"name"`
	Scope        string             `json:"scope,omitempty"` // global, local, or "" (legacy)
	Git          *Git               `json:"git,omitempty"`
	Dir          string             `json:"dir,omitempty"`     // absolute, or ~ or ~/x; expanded on the node at each launch
	Tool         string             `json:"tool"`              // a tool name recorded on the node
	Config       string             `json:"config,omitempty"`  // a configuration of Tool; "" = the tool's default
	Configs      []hosts.ToolConfig `json:"configs,omitempty"` // project-specific overrides of Tool's configurations
	Bindings     []Binding          `json:"bindings,omitempty"`
	Workers      string             `json:"workers,omitempty"`
	Mount        bool               `json:"mount,omitempty"` // bind-mount Dir read-write at /work in a contained worker
	Env          *Env               `json:"env,omitempty"`
	Services     []string           `json:"services,omitempty"` // service interfaces its container workers may call
	AllowedHosts []string           `json:"allowed_hosts,omitempty"`
	Node         string             `json:"node,omitempty"`       // canonical tailnet node name (or "local" when unjoined); "" = fleet-wide (legacy)
	Nodes        []string           `json:"nodes,omitempty"`      // assigned tailnet node names for scope global
	NoSummary    bool               `json:"no_summary,omitempty"` // no text of its topics goes to summary/1
	AddedAt      time.Time          `json:"added_at"`

	// Container fields. A project with a Host runs its tool in that container host.
	Host     string `json:"host,omitempty"`      // container host name; "" = the tool runs on the node itself
	Mode     string `json:"mode,omitempty"`      // ephemeral (default when Host is set) or persistent
	Adapter  string `json:"adapter,omitempty"`   // for a tool with no built-in adapter
	ToolPath string `json:"tool_path,omitempty"` // absolute path inside the container; "" = command -v

	// Isolation is standard (a shared-kernel container, the default) or vm. "" reads as standard.
	Isolation string `json:"isolation,omitempty"`
}

// EffectiveIsolation is Isolation, or standard when none is set.
func (p Project) EffectiveIsolation() string {
	if p.Isolation == "" {
		return IsolationStandard
	}
	return p.Isolation
}

// EffectiveMode is Mode, or ephemeral when a Host has none. A project with no Host has no mode.
func (p Project) EffectiveMode() string {
	if p.Mode == "" && p.Host != "" {
		return ModeEphemeral
	}
	return p.Mode
}

// AllowsHost reports whether a worker for p may start on host. An empty list allows any host.
func (p Project) AllowsHost(host string) bool {
	return len(p.AllowedHosts) == 0 || slices.Contains(p.AllowedHosts, host)
}

// ToolWith overlays p's own tool configurations onto t when t is p's tool.
// Each project configuration replaces a global one of the same name, and any rest are appended.
// The default configuration name is unchanged.
func (p Project) ToolWith(t hosts.Tool) hosts.Tool {
	if t.Name != p.Tool || len(p.Configs) == 0 {
		return t
	}
	out := t
	out.Configs = slices.Clone(t.Configs)
	for _, c := range p.Configs {
		if i := slices.IndexFunc(out.Configs, func(x hosts.ToolConfig) bool { return x.Name == c.Name }); i >= 0 {
			out.Configs[i] = c
		} else {
			out.Configs = append(out.Configs, c)
		}
	}
	return out
}

type File struct {
	Projects []Project `json:"projects"`
}

// HostRefusal is the refusal of a start or resume of a project's worker on a host its allowed-hosts list leaves out.
type HostRefusal struct {
	Project string
	Host    string
	Allowed []string
}

func (e *HostRefusal) Error() string {
	return fmt.Sprintf("project %q may not run on %s", e.Project, e.Host)
}

func (e *HostRefusal) Hint() string {
	return fmt.Sprintf("allowed hosts: %s; change with: op project set %s --hosts ...", strings.Join(e.Allowed, ", "), e.Project)
}

// CheckHost is the allowed-hosts rule of every start and resume door. name picks the project; with name "",
// dir picks it by folder (ForDir with this user's home, the match the worker setting uses). No project,
// a project this record does not hold, or one with no list gives nil.
func (f File) CheckHost(host, name, dir string) *HostRefusal {
	var p Project
	var found bool
	if name != "" {
		p, found = f.Find(name)
	} else if dir != "" {
		home, _ := os.UserHomeDir()
		p, found = f.ForDir(home, dir)
	}
	if !found || p.AllowsHost(host) {
		return nil
	}
	return &HostRefusal{Project: p.Name, Host: host, Allowed: p.AllowedHosts}
}

var (
	ErrNotFound = errors.New("no such project")
	ErrExists   = errors.New("project already exists")
	ErrInvalid  = errors.New("invalid project")
)

// namePattern is the session name rule, which a project name and a tool name both follow.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

func path(stateDir string) string { return filepath.Join(stateDir, FileName) }

// A missing file is no projects; unknown fields are ignored, so later fields need no migration.
func Load(stateDir string) (File, error) {
	b, err := chiefpin.Current(stateDir)
	if err != nil {
		return File{}, err
	}
	if b != nil {
		var f File
		var err error
		if f.Projects, err = decodeProjects(b.Projects); err != nil {
			return File{}, fmt.Errorf("the chief's projects: %w", err)
		}
		if f.Projects == nil {
			f.Projects = []Project{}
		}
		return f, nil
	}
	data, err := os.ReadFile(path(stateDir))
	if errors.Is(err, fs.ErrNotExist) {
		return File{Projects: []Project{}}, nil
	}
	if err != nil {
		return File{}, fmt.Errorf("read %s: %w", path(stateDir), err)
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, fmt.Errorf("%s: %w", path(stateDir), err)
	}
	if f.Projects == nil {
		f.Projects = []Project{}
	}
	return f, nil
}

func (f File) Find(name string) (Project, bool) {
	for _, p := range f.Projects {
		if p.Name == name {
			return p, true
		}
	}
	return Project{}, false
}

// ForDir finds the first project whose folder resolves to dir.
func (f File) ForDir(home, dir string) (Project, bool) {
	resolve := func(dir string) string {
		path, err := ExpandDir(home, dir)
		if err != nil || !filepath.IsAbs(path) {
			return ""
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return ""
		}
		return resolved
	}
	if target := resolve(dir); target != "" {
		info, err := os.Stat(target)
		if err == nil && info.IsDir() {
			for _, p := range f.Projects {
				if resolve(p.Dir) == target {
					return p, true
				}
			}
		}
	}
	return Project{}, false
}

// edit serialises the read-modify-write of Put and Remove: the node serves requests concurrently and two edits must not lose one.
var edit sync.Mutex

// Put without create updates only: an unknown name is ErrNotFound.
func Put(stateDir string, p Project, create bool) (updated bool, err error) {
	if err := chiefpin.Guard(stateDir); err != nil {
		return false, err
	}
	if err := checkPut(p, create); err != nil {
		return false, err
	}
	edit.Lock()
	defer edit.Unlock()
	f, err := Load(stateDir)
	if err != nil {
		return false, err
	}
	f.Projects, updated, err = upsert(f.Projects, p, create)
	if err != nil {
		return false, err
	}
	if err := atomicfile.WriteJSON(path(stateDir), f, 0o600); err != nil {
		return updated, err
	}
	chiefpin.Changed()
	return updated, nil
}

func Remove(stateDir, name string) error {
	if err := chiefpin.Guard(stateDir); err != nil {
		return err
	}
	edit.Lock()
	defer edit.Unlock()
	f, err := Load(stateDir)
	if err != nil {
		return err
	}
	kept, found := without(f.Projects, name)
	if !found {
		return fmt.Errorf("project %q: %w", name, ErrNotFound)
	}
	// The grants and the credential go first: if they cannot be dropped the project stays, so a project
	// never outlives its removal with a live credential.
	recErr, err := mcp.DropProject(stateDir, name)
	if err != nil {
		return fmt.Errorf("drop the MCP grants of project %q: %w", name, err)
	}
	if recErr != nil {
		// A narrowing is never held back by the record.
		log.Printf("project %q: the MCP grants are dropped but the record failed: %v", name, recErr)
	}
	f.Projects = kept
	if err := atomicfile.WriteJSON(path(stateDir), f, 0o600); err != nil {
		return err
	}
	chiefpin.Changed()
	return nil
}

// ValidName's error text is ready to use as a hint.
func ValidName(name string) error {
	if name == Default {
		return fmt.Errorf("%w: the default project is implicit", ErrInvalid)
	}
	if !namePattern.MatchString(name) {
		return fmt.Errorf("%w: a project name uses a-z, 0-9 and -, starts with a letter or digit, up to 41 characters", ErrInvalid)
	}
	return nil
}

func Validate(p Project) error {
	if err := ValidName(p.Name); err != nil {
		return err
	}
	if !validDirShape(p.Dir) && (p.Dir != "" || p.Git == nil) {
		return fmt.Errorf("%w: dir %q is not an absolute path, ~ or ~/<folder>", ErrInvalid, p.Dir)
	}
	if !namePattern.MatchString(p.Tool) {
		return fmt.Errorf("%w: tool %q is not a tool name", ErrInvalid, p.Tool)
	}
	if p.Config != "" {
		if err := hosts.ValidName(p.Config); err != nil {
			return fmt.Errorf("%w: configuration %q: %v", ErrInvalid, p.Config, err)
		}
	}
	seenConfigs := map[string]bool{}
	for _, c := range p.Configs {
		if err := c.Validate(); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if seenConfigs[c.Name] {
			return fmt.Errorf("%w: configuration %s is listed twice", ErrInvalid, c.Name)
		}
		seenConfigs[c.Name] = true
	}
	secrets, envs := map[string]bool{}, map[string]bool{}
	for _, b := range p.Bindings {
		if err := secret.ValidName(b.Secret); err != nil {
			return fmt.Errorf("%w: secret %q: %v", ErrInvalid, b.Secret, err)
		}
		if err := secret.ValidEnvName(b.Env); err != nil {
			return fmt.Errorf("%w: variable %q: %v", ErrInvalid, b.Env, err)
		}
		if secrets[b.Secret] || envs[b.Env] {
			return fmt.Errorf("%w: secret %q and variable %q are each bound once", ErrInvalid, b.Secret, b.Env)
		}
		secrets[b.Secret], envs[b.Env] = true, true
	}
	if p.Workers != "" && p.Workers != "host" && p.Workers != "container" && p.Workers != "vm" {
		return fmt.Errorf("%w: workers %q is not host, container, vm or inherit", ErrInvalid, p.Workers)
	}
	if p.Workers != "" && (p.Host != "" || p.Mode != "") {
		return fmt.Errorf("%w: project %s runs in its container host and cannot set workers", ErrInvalid, p.Name)
	}
	if p.Git != nil {
		if p.Host != "" || p.Mode != "" {
			return fmt.Errorf("%w: project %s runs in its container host and cannot set a Git source", ErrInvalid, p.Name)
		}
		if err := p.Git.Validate(); err != nil {
			return err
		}
	}
	if p.Mount {
		if p.Scope != ScopeLocal || p.Dir == "" || p.Git != nil || p.Host != "" || p.Mode != "" {
			return fmt.Errorf("%w: mount needs scope local and a dir, and no Git source or container host", ErrInvalid)
		}
		if slices.Contains(strings.FieldsFunc(p.Dir, func(r rune) bool { return r == '/' || r == '\\' }), "..") {
			return fmt.Errorf("%w: a mounted dir has no .. element: %q", ErrInvalid, p.Dir)
		}
	}
	if p.Env != nil {
		if err := p.Env.Validate(); err != nil {
			return err
		}
	}
	if err := validateHostList(p.AllowedHosts, "allowed host", true); err != nil {
		return err
	}
	if p.Node != "" {
		if p.Node == hosts.Local && p.Scope != ScopeLocal {
			return fmt.Errorf("%w: node %q is not allowed; pass a node's tailnet name", ErrInvalid, p.Node)
		}
		if p.Node != hosts.Local {
			if err := hosts.ValidName(p.Node); err != nil {
				return fmt.Errorf("%w: node %q: %v", ErrInvalid, p.Node, err)
			}
		}
	}
	switch p.Scope {
	case "":
		if len(p.Nodes) > 0 {
			return fmt.Errorf("%w: nodes requires scope global", ErrInvalid)
		}
	case ScopeGlobal:
		if p.Git == nil {
			return fmt.Errorf("%w: global project requires a Git source", ErrInvalid)
		}
		if p.Dir != "" {
			return fmt.Errorf("%w: global project cannot set dir", ErrInvalid)
		}
		if p.Node != "" {
			return fmt.Errorf("%w: global project cannot set node", ErrInvalid)
		}
	case ScopeLocal:
		if p.Node == "" {
			return fmt.Errorf("%w: local project requires node", ErrInvalid)
		}
		if len(p.Nodes) > 0 {
			return fmt.Errorf("%w: local project cannot set nodes", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: scope %q is not global or local", ErrInvalid, p.Scope)
	}
	if err := validateHostList(p.Nodes, "assigned node", false); err != nil {
		return err
	}
	return validateContainer(p)
}

func validateHostList(list []string, label string, allowLocal bool) error {
	seen := make(map[string]bool, len(list))
	for _, name := range list {
		if name == "" {
			return fmt.Errorf("%w: %s is empty", ErrInvalid, label)
		}
		if name == hosts.Local {
			if !allowLocal {
				return fmt.Errorf("%w: node %q is not allowed in nodes; pass a node's tailnet name", ErrInvalid, name)
			}
		} else if err := hosts.ValidName(name); err != nil {
			return fmt.Errorf("%w: %s %q: %v", ErrInvalid, label, name, err)
		}
		if seen[name] {
			return fmt.Errorf("%w: %s %q is listed more than once", ErrInvalid, label, name)
		}
		seen[name] = true
	}
	return nil
}

func (g Git) Validate() error {
	raw := g.URL
	if raw == "" || strings.HasPrefix(raw, "-") ||
		strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("%w: Git URL %q is not valid", ErrInvalid, raw)
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return fmt.Errorf("%w: Git URL %q: %v", ErrInvalid, raw, err)
		}
		if u.User != nil {
			if _, hasPass := u.User.Password(); hasPass {
				return fmt.Errorf("%w: Git URL must not contain a password", ErrInvalid)
			}
		}
		switch strings.ToLower(u.Scheme) {
		case "https", "http", "ssh", "git":
			if u.Host == "" {
				return fmt.Errorf("%w: Git URL %q needs a host", ErrInvalid, raw)
			}
			return nil
		case "file":
			if u.Path == "" {
				return fmt.Errorf("%w: file Git URL %q needs a path", ErrInvalid, raw)
			}
			return nil
		default:
			return fmt.Errorf("%w: Git URL scheme %q is not supported; use https, http, ssh, git, file or [user@]host:path", ErrInvalid, u.Scheme)
		}
	}
	left, rest, ok := strings.Cut(raw, ":")
	if ok && left != "" && rest != "" && !strings.Contains(left, "/") {
		host := left
		if user, h, hasAt := strings.Cut(left, "@"); hasAt {
			if user == "" || h == "" || strings.Contains(user, ":") {
				return fmt.Errorf("%w: Git URL %q is not valid", ErrInvalid, raw)
			}
			host = h
		}
		if !strings.HasPrefix(host, "-") {
			return nil
		}
	}
	return fmt.Errorf("%w: Git URL %q must use https, http, ssh, git, file or [user@]host:path", ErrInvalid, raw)
}

func validateContainer(p Project) error {
	if p.Mode != "" && p.Mode != ModeEphemeral && p.Mode != ModePersistent {
		return fmt.Errorf("%w: mode %q is not %s or %s", ErrInvalid, p.Mode, ModePersistent, ModeEphemeral)
	}
	if p.Isolation != "" && p.Isolation != IsolationStandard && p.Isolation != IsolationVM {
		return fmt.Errorf("%w: isolation %q is not %s or %s", ErrInvalid, p.Isolation, IsolationStandard, IsolationVM)
	}
	if p.Host == "" {
		if p.Mode != "" || p.Isolation != "" || p.Adapter != "" || p.ToolPath != "" {
			return fmt.Errorf("%w: mode, isolation, adapter and tool path need a container host", ErrInvalid)
		}
		return nil
	}
	if p.Host == hosts.Local {
		return fmt.Errorf("%w: host %q is the node itself, not a container", ErrInvalid, p.Host)
	}
	if err := hosts.ValidName(p.Host); err != nil {
		return fmt.Errorf("%w: host: %v", ErrInvalid, err)
	}
	if p.Adapter != "" && !slices.Contains(tools.Adapters(), p.Adapter) {
		return fmt.Errorf("%w: adapter %q is not one of %s", ErrInvalid, p.Adapter, strings.Join(tools.Adapters(), ", "))
	}
	if p.ToolPath != "" && !validToolPath(p.ToolPath) {
		return fmt.Errorf("%w: tool path %q is not an absolute path without .. elements", ErrInvalid, p.ToolPath)
	}
	return nil
}

func validToolPath(path string) bool {
	if !strings.HasPrefix(path, "/") || strings.ContainsRune(path, 0) {
		return false
	}
	return !slices.Contains(strings.Split(path, "/"), "..")
}

func validDirShape(dir string) bool {
	return filepath.IsAbs(dir) || hosts.IsWindowsAbs(dir) || strings.HasPrefix(dir, "/") ||
		dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`)
}

// ExpandDir turns a leading ~ or ~/ into home. ~user is ErrInvalid; any other string is unchanged.
func ExpandDir(home, dir string) (string, error) {
	if !strings.HasPrefix(dir, "~") {
		return dir, nil
	}
	if dir == "~" {
		return home, nil
	}
	if strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		return filepath.Join(home, filepath.FromSlash(dir[2:])), nil
	}
	return "", fmt.Errorf("%w: only ~ and ~/ are expanded", ErrInvalid)
}

func overlayEdit(hash func(*chiefpin.Bundle) string, fn func([]Project) ([]Project, error)) error {
	return chiefpin.AddOverlay(hash, func(b *chiefpin.Bundle) error {
		all, err := decodeProjects(b.Projects)
		if err != nil {
			return err
		}
		next, err := fn(all)
		if err != nil {
			return err
		}
		b.Projects, err = json.Marshal(next)
		return err
	})
}

// OverlayPut is Put on the pinned node's copy of its chief's projects: memory only, taken again after
// each pull until the node restarts, and dropped once the chief's record of the project differs from the one
// it was made on.
func OverlayPut(p Project, create bool) (updated bool, err error) {
	if err := checkPut(p, create); err != nil {
		return false, err
	}
	hash := func(b *chiefpin.Bundle) string { return chiefpin.RecordHash(b.Projects, p.Name) }
	err = overlayEdit(hash, func(all []Project) ([]Project, error) {
		var next []Project
		next, updated, err = upsert(all, p, create)
		return next, err
	})
	return updated, err
}

// OverlayRemove is Remove on the pinned node's copy; it stays until the node restarts. The node's own MCP
// grants are not touched.
func OverlayRemove(name string) error {
	return overlayEdit(nil, func(all []Project) ([]Project, error) {
		kept, found := without(all, name)
		if !found {
			return nil, fmt.Errorf("project %q: %w", name, ErrNotFound)
		}
		return kept, nil
	})
}

// decodeProjects reads a projects list; empty or null is none.
func decodeProjects(raw json.RawMessage) ([]Project, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var all []Project
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, err
	}
	return all, nil
}

// checkPut refuses a put that cannot be stored: a create with no scope, or an invalid project.
func checkPut(p Project, create bool) error {
	if create && p.Scope == "" {
		return fmt.Errorf("%w: scope is required (global or local)", ErrInvalid)
	}
	return Validate(p)
}

// upsert replaces every project named p.Name (update) or appends p (create); the other case is ErrNotFound or ErrExists.
func upsert(all []Project, p Project, create bool) (out []Project, updated bool, err error) {
	for i := range all {
		if all[i].Name != p.Name {
			continue
		}
		if create {
			return all, false, fmt.Errorf("project %q: %w", p.Name, ErrExists)
		}
		p.AddedAt = all[i].AddedAt
		all[i], updated = p, true
	}
	if updated {
		return all, true, nil
	}
	if !create {
		return all, false, fmt.Errorf("project %q: %w", p.Name, ErrNotFound)
	}
	if p.AddedAt.IsZero() {
		p.AddedAt = time.Now().UTC().Truncate(time.Second)
	}
	return append(all, p), false, nil
}

// without is all minus the projects named name; an empty result is a non-nil empty slice.
func without(all []Project, name string) (kept []Project, found bool) {
	kept = slices.DeleteFunc(slices.Clone(all), func(x Project) bool { return x.Name == name })
	if kept == nil {
		kept = []Project{}
	}
	return kept, len(kept) != len(all)
}
