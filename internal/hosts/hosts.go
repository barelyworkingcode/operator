package hosts

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/mount"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/tools"
)

const (
	FileName      = "hosts.json"
	Local         = "local"
	KindLocal     = "local"
	KindContainer = "container"
	KindNode      = "node"
	Persistent    = "persistent"
	Ephemeral     = "ephemeral"
)

// Where a mount came from. An entry without an origin counts as OriginHost.
const (
	OriginTemplate = "template"
	OriginHost     = "host"
)

const (
	fileMode = 0o600
	dirMode  = 0o700
)

var (
	ErrNotFound = container.ErrNotFound
	ErrExists   = errors.New("already exists")
	ErrInvalid  = errors.New("invalid host name")
)

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

type Host struct {
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	Container *Container `json:"container,omitempty"`
	Node      *Node      `json:"node,omitempty"`
	// LegacySSH only lets a pre-removal kind ssh entry decode; normalize turns it into a node and clears it.
	LegacySSH *legacySSH `json:"ssh,omitempty"`
	// LegacyVM only lets a pre-removal kind vm entry decode, so validate can name it; nothing writes it.
	LegacyVM json.RawMessage `json:"vm,omitempty"`
	Facts    *Facts          `json:"facts,omitempty"`
	Tools    []Tool          `json:"tools,omitempty"`

	Secrets []SecretBinding `json:"secrets,omitempty"`

	// Isolation is the node's minimum isolation and the engine it runs each level on (kinds local and node).
	Isolation *Isolation `json:"isolation,omitempty"`
}

// Isolation is a node's record: Minimum is host, container or vm; Offers maps container and vm to the engine that runs it. Nested is a retired key kept so old files load; nothing reads it.
type Isolation struct {
	Minimum string            `json:"minimum"`
	Offers  map[string]string `json:"offers"`
	Nested  bool              `json:"nested,omitempty"` // retired
}

// Validate checks the words of a record: the minimum is host, container or vm, the offers are keyed container or vm and name an engine, and a minimum above host has its engine.
func (i Isolation) Validate(host string) error {
	if m := i.Minimum; m != "host" && m != "container" && m != "vm" {
		return fmt.Errorf("host %q: isolation minimum %q is not host, container or vm", host, m)
	}
	for level, engine := range i.Offers {
		if (level != "container" && level != "vm") || engine == "" {
			return fmt.Errorf("host %q: isolation offers need container or vm mapped to an engine", host)
		}
	}
	if i.Minimum != "host" && i.Offers[i.Minimum] == "" {
		return fmt.Errorf("host %q: isolation minimum %s has no engine in offers", host, i.Minimum)
	}
	return nil
}

// Facts is the last probe of a host; the next probe replaces it.
type Facts struct {
	protocol.ProbeResult
	ProbedAt time.Time `json:"probed_at"`
}

// Tool is an agent tool the owner recorded as runnable on the host.
type Tool struct {
	Name    string       `json:"name"`
	Path    string       `json:"path"`
	Version string       `json:"version"`
	Adapter string       `json:"adapter"`
	Configs []ToolConfig `json:"configs,omitempty"`
	Default string       `json:"default,omitempty"`
	Args    []string     `json:"args,omitempty"` // launch arguments, one argv element each, after the adapter's own
	Dir     string       `json:"dir,omitempty"`  // the folder the page's New session form starts in; a start folder only
	AddedAt time.Time    `json:"added_at"`
}

// Mount is a mount of a host's container and where it came from.
type Mount struct {
	mount.Mount
	Origin string `json:"origin,omitempty"`
}

// FromHost is true for a mount the host added itself, and for one with no origin.
func (m Mount) FromHost() bool { return m.Origin != OriginTemplate }

// Template and TemplateRevision are read from older files and ignored.
type Container struct {
	Template         string  `json:"template,omitempty"`
	TemplateRevision string  `json:"template_revision,omitempty"`
	Image            string  `json:"image"`
	Lifetime         string  `json:"lifetime"`
	Volume           string  `json:"volume,omitempty"`
	CPUs             int     `json:"cpus,omitempty"`
	Memory           string  `json:"memory,omitempty"`
	Mounts           []Mount `json:"mounts"`
	// NodeMain marks a container whose main process is the node, run with the runtime's init.
	NodeMain bool `json:"node_main,omitempty"`
	// Trust is read from an old hosts.json and dropped: nodes are not rated.
	Trust string `json:"trust,omitempty"`
	// NodeVolume holds the node's tailnet state, so a persistent host stays one device. Hosts from before it have none.
	NodeVolume string `json:"node_volume,omitempty"`
	// DeviceID is the tailnet's id of the host's device, kept for rm --destroy.
	DeviceID string `json:"device_id,omitempty"`
	// PeerID is the tailnet's id of the host's device, however it joined; it names a container worker as a caller.
	PeerID string `json:"peer_id,omitempty"`
	// HostKey is the key the host's own doors present to the container's node as the operator; the container holds only its hash. Containers from before it have none.
	HostKey string `json:"host_key,omitempty"`
	// Runtime is the container runtime that holds the host's container: driver:<name>. A retired "docker" or "cloudhv" still loads, and "" reads as "docker".
	Runtime string `json:"runtime,omitempty"`
	// Engine is a read-only alias of Runtime: Load moves it into Runtime, so op writes only runtime.
	Engine string `json:"engine,omitempty"`
	// Project is the project this host was made for; "" for any other host.
	Project string `json:"project,omitempty"`
	// MCPGrants opens Project's MCP grants to every session of the container. Only a start by the chief or the owner sets it.
	MCPGrants bool `json:"mcp_grants,omitempty"`
	// Worker marks a container made for one worker session that op may start on demand.
	Worker bool   `json:"worker,omitempty"`
	Dir    string `json:"dir,omitempty"`
	Topic  string `json:"topic,omitempty"`
	// History and Restored are read from an old hosts.json and dropped: worker history is gone.
	History  []string `json:"history,omitempty"`
	Restored bool     `json:"restored,omitempty"`
	// Starting marks a worker container whose first session the node has not accepted yet; the idle sweep leaves it.
	Starting bool `json:"starting,omitempty"`
}

// RuntimeName is the runtime of the host: "docker", a retired engine, when the entry names none.
func (c Container) RuntimeName() string {
	if c.Runtime == "" {
		return "docker"
	}
	return c.Runtime
}

// Node is a machine on the tailnet. op reaches it only there.
type Node struct {
	Tailnet *Tailnet `json:"tailnet,omitempty"` // absent: the host name, any node id
	OS      string   `json:"os,omitempty"`      // from hello: linux | darwin | windows
}

// legacySSH is the ssh block of an old hosts.json, decoded so the entry can migrate to a node.
type legacySSH struct {
	Alias    string   `json:"alias"`
	Config   string   `json:"config,omitempty"`
	OpPath   string   `json:"op_path,omitempty"`
	OS       string   `json:"os,omitempty"`
	DeviceID string   `json:"device_id,omitempty"`
	Tailnet  *Tailnet `json:"tailnet,omitempty"`
}

// Tailnet is the recorded tailnet identity of a node host.
type Tailnet struct {
	Name string `json:"name"`
}

// UnmarshalJSON reads and drops the node_id an older hosts.json recorded: op no longer pins a node id.
func (t *Tailnet) UnmarshalJSON(data []byte) error {
	var v struct {
		Name   string `json:"name"`
		NodeID string `json:"node_id"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return err
	}
	t.Name = v.Name
	return nil
}

var tailnetNamePattern = regexp.MustCompile(`^[a-z0-9-]{1,63}$`)

// ValidTailnetName checks a tailnet name: a-z, 0-9 and -, 1 to 63 characters.
func ValidTailnetName(s string) error {
	if !tailnetNamePattern.MatchString(s) {
		return fmt.Errorf("tailnet name %q is not valid: use a-z, 0-9 and -, 1 to 63 characters", s)
	}
	return nil
}

// TailnetName is the name op tries on the tailnet: the recorded one, else the host name.
func (h Host) TailnetName() string {
	if h.Node != nil && h.Node.Tailnet != nil && h.Node.Tailnet.Name != "" {
		return h.Node.Tailnet.Name
	}
	return h.Name
}

// OSWindows is the os a Windows node reports.
const OSWindows = "windows"

// IsWindowsAbs reports whether p is X:\... or \\server\share\...
func IsWindowsAbs(p string) bool {
	if len(p) >= 3 && p[1] == ':' && p[2] == '\\' && (p[0] >= 'A' && p[0] <= 'Z' || p[0] >= 'a' && p[0] <= 'z') {
		return true
	}
	return strings.HasPrefix(p, `\\`) && len(p) > 2 && p[2] != '\\'
}

func (n Node) validate(name string) error {
	if n.Tailnet != nil {
		if err := ValidTailnetName(n.Tailnet.Name); err != nil {
			return fmt.Errorf("host %q: %w; fix %s", name, err, FileName)
		}
	}
	return nil
}

type File struct {
	Hosts []Host `json:"hosts"`
}

func Path(stateDir string) string { return filepath.Join(stateDir, FileName) }

// Load reads hosts.json. A missing file is not an error. The result always starts with local.
func Load(stateDir string) (File, error) {
	f, err := loadFile(stateDir)
	if err != nil {
		return File{}, err
	}
	b, err := chiefpin.Current(stateDir)
	if err != nil || b == nil {
		return f, err
	}
	var tools []Tool
	var secrets []SecretBinding
	var iso *Isolation
	if err := decodeRaw(b.Tools, &tools); err != nil {
		return File{}, fmt.Errorf("the chief's tools: %w", err)
	}
	if err := decodeRaw(b.HostSecrets, &secrets); err != nil {
		return File{}, fmt.Errorf("the chief's host secrets: %w", err)
	}
	if err := decodeRaw(b.Isolation, &iso); err != nil {
		return File{}, fmt.Errorf("the chief's isolation record: %w", err)
	}
	for i := range f.Hosts {
		if f.Hosts[i].Name == Local {
			f.Hosts[i].Tools, f.Hosts[i].Secrets, f.Hosts[i].Isolation = tools, secrets, iso
		}
	}
	return f, nil
}

func decodeRaw(raw json.RawMessage, v any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return json.Unmarshal(raw, v)
}

func loadFile(stateDir string) (File, error) {
	path := Path(stateDir)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return File{Hosts: []Host{{Name: Local, Kind: KindLocal}}}, nil
	}
	if err != nil {
		return File{}, fmt.Errorf("read %s: %w", path, err)
	}
	var f File
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return File{}, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return File{}, fmt.Errorf("%s: unexpected data after the JSON document", path)
	}
	if err := f.normalize(); err != nil {
		return File{}, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

func (f *File) normalize() error {
	seen := map[string]bool{}
	hasLocal := false
	for i, h := range f.Hosts {
		if seen[h.Name] {
			return fmt.Errorf("host %q is listed twice", h.Name)
		}
		seen[h.Name] = true
		if h.Name == Local {
			hasLocal = true
		}
		if h.Container != nil {
			f.Hosts[i].Container.Trust = ""
			f.Hosts[i].Container.History = nil
			f.Hosts[i].Container.Restored = false
		}
		if h.Kind == "ssh" {
			n := &Node{}
			if l := h.LegacySSH; l != nil {
				n.Tailnet = l.Tailnet
				if l.OS == OSWindows {
					n.OS = OSWindows
				}
			}
			f.Hosts[i].Kind, f.Hosts[i].Node, f.Hosts[i].LegacySSH = KindNode, n, nil
			h = f.Hosts[i]
		}
		if c := h.Container; c != nil && c.Engine != "" {
			if c.Runtime != "" && c.Runtime != c.Engine {
				return fmt.Errorf("host #%d: host %q: engine %q and runtime %q differ; keep runtime", i+1, h.Name, c.Engine, c.Runtime)
			}
			c.Runtime, c.Engine = c.Engine, ""
		}
		if err := h.validate(); err != nil {
			return fmt.Errorf("host #%d: %w", i+1, err)
		}
	}
	if !hasLocal {
		f.Hosts = append([]Host{{Name: Local, Kind: KindLocal}}, f.Hosts...)
		return nil
	}
	sort.SliceStable(f.Hosts, func(i, j int) bool { return f.Hosts[i].Name == Local && f.Hosts[j].Name != Local })
	return nil
}

func (h Host) validate() error {
	if h.Isolation != nil {
		if h.Kind != KindLocal && h.Kind != KindNode {
			return fmt.Errorf("host %q: isolation applies to the local host and node hosts", h.Name)
		}
		if err := h.Isolation.Validate(h.Name); err != nil {
			return err
		}
	}
	for _, t := range h.Tools {
		if err := validateConfigs(t); err != nil {
			return fmt.Errorf("tool %s on %s: %w", t.Name, h.Name, err)
		}
	}
	if err := validateSecrets(h.Name, h.Secrets); err != nil {
		return err
	}
	switch h.Kind {
	case KindLocal:
		if h.Name != Local {
			return fmt.Errorf("host %q: kind local is reserved for the host %q", h.Name, Local)
		}
		if h.Container != nil || h.Node != nil {
			return fmt.Errorf("host %q: kind local takes no container or node block", h.Name)
		}
	case KindContainer:
		if !namePattern.MatchString(h.Name) || h.Name == Local {
			return fmt.Errorf("host name %q is not valid", h.Name)
		}
		if h.Container == nil {
			return fmt.Errorf("host %q: kind container needs a container block", h.Name)
		}
		if h.Node != nil {
			return fmt.Errorf("host %q: kind container takes no node block", h.Name)
		}
		return h.Container.validate(h.Name)
	case KindNode:
		if !namePattern.MatchString(h.Name) || h.Name == Local {
			return fmt.Errorf("host name %q is not valid", h.Name)
		}
		if h.Container != nil {
			return fmt.Errorf("host %q: kind node takes no container block", h.Name)
		}
		if h.Node != nil {
			return h.Node.validate(h.Name)
		}
	case "vm":
		return fmt.Errorf("host %q: kind vm is no longer supported (op no longer manages VMs); delete this entry from hosts.json, then run: op node add %s", h.Name, h.Name)
	default:
		return fmt.Errorf("host %q: kind %q is not local, container or node", h.Name, h.Kind)
	}
	return nil
}

func (c Container) validate(name string) error {
	if c.Image == "" {
		return fmt.Errorf("host %q: container needs an image", name)
	}
	if c.Lifetime != Persistent && c.Lifetime != Ephemeral {
		return fmt.Errorf("host %q: lifetime %q is not persistent or ephemeral", name, c.Lifetime)
	}
	if c.CPUs < 0 {
		return fmt.Errorf("host %q: cpus must not be negative", name)
	}
	if c.Runtime != "" && !container.Valid(c.Runtime) && !container.Retired(c.Runtime) {
		return fmt.Errorf("host %q: runtime %q is not driver:<name>", name, c.Runtime)
	}
	for _, m := range c.Mounts {
		switch m.Origin {
		case "", OriginTemplate, OriginHost:
		default:
			return fmt.Errorf("host %q: mount origin %q is not template or host; fix or remove it in hosts.json", name, m.Origin)
		}
		if err := m.Validate(); err != nil {
			return fmt.Errorf("host %q: mount: %w", name, err)
		}
	}
	return nil
}

// ValidName checks the host-name syntax. The reserved name local passes here;
// Add refuses it.
func ValidName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("%w %q: use a-z, 0-9 and -, up to 41 characters", ErrInvalid, name)
	}
	return nil
}

// KnowsPeer reports whether a row is named name, or reaches it on the tailnet by that name.
func KnowsPeer(rows []Host, name string) bool {
	return slices.ContainsFunc(rows, func(h Host) bool { return h.Name == name || h.TailnetName() == name })
}

// RuntimeKind is how container row h isolates its node: "container" on the engine the local row offers
// for container, "vm" on the engine it offers for vm, "" when neither
// names the row's runtime. A start checks that the engine's isolation matches its level, so the level decides.
func (f File) RuntimeKind(h Host) string {
	local, _ := f.Find(Local)
	if h.Container == nil || local.Isolation == nil {
		return ""
	}
	switch h.Container.RuntimeName() {
	case local.Isolation.Offers["container"]:
		return "container"
	case local.Isolation.Offers["vm"]:
		return "vm"
	}
	return ""
}

func (f File) Find(name string) (Host, bool) {
	for _, h := range f.Hosts {
		if h.Name == name {
			return h, true
		}
	}
	return Host{}, false
}

// ToolFor returns the global (local) record of name. When host is a container row that
// records name, it takes that row's Path and Version (or that row's record if local has none).
func (f File) ToolFor(host, name string) (Tool, bool) {
	var global Tool
	hasGlobal := false
	if loc, ok := f.Find(Local); ok {
		for _, t := range loc.Tools {
			if t.Name == name {
				global = t
				hasGlobal = true
				break
			}
		}
	}
	if host != Local {
		if h, ok := f.Find(host); ok && h.Kind == KindContainer {
			for _, ct := range h.Tools {
				if ct.Name == name {
					if !hasGlobal {
						return ct, true
					}
					global.Path = ct.Path
					global.Version = ct.Version
					return global, true
				}
			}
		}
	}
	return global, hasGlobal
}

func locked(stateDir string, fn func() (bool, error)) error {
	var changed bool
	err := WithLock(stateDir, func() error {
		var err error
		changed, err = fn()
		return err
	})
	if err == nil && changed {
		chiefpin.Changed()
	}
	return err
}

func Save(stateDir string, f File) error {
	return locked(stateDir, func() (bool, error) { return saveUnlocked(stateDir, f) })
}

func saveUnlocked(stateDir string, f File) (bool, error) {
	if err := f.normalize(); err != nil {
		return false, err
	}
	if _, pinned, err := chiefpin.Pinned(stateDir); err != nil {
		return false, err
	} else if pinned {
		// The local row's tools and secrets are the chief's, held in memory; the file keeps none.
		f.Hosts = append([]Host(nil), f.Hosts...)
		for i := range f.Hosts {
			if f.Hosts[i].Name == Local {
				f.Hosts[i].Tools, f.Hosts[i].Secrets = nil, nil
			}
		}
	}
	old, _ := loadFile(stateDir) // an unreadable file counts as changed
	if err := os.MkdirAll(stateDir, dirMode); err != nil {
		return false, fmt.Errorf("create %s: %w", stateDir, err)
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return false, err
	}
	if err := atomicfile.Write(Path(stateDir), append(data, '\n'), fileMode); err != nil {
		return false, err
	}
	return bundleConfig(old) != bundleConfig(f), nil
}

// Add appends a container host. A taken name, and local, wrap ErrExists.
func Add(stateDir string, h Host) error {
	return locked(stateDir, func() (bool, error) {
		f, err := Load(stateDir)
		if err != nil {
			return false, err
		}
		if _, ok := f.Find(h.Name); ok {
			return false, fmt.Errorf("host %q: %w", h.Name, ErrExists)
		}
		if err := h.validate(); err != nil {
			return false, err
		}
		f.Hosts = append(f.Hosts, h)
		return saveUnlocked(stateDir, f)
	})
}

// Remove drops a host. An unknown name wraps ErrNotFound; local cannot be removed.
func Remove(stateDir, name string) error {
	if name == Local {
		return fmt.Errorf("host %q cannot be removed", name)
	}
	return locked(stateDir, func() (bool, error) {
		f, err := Load(stateDir)
		if err != nil {
			return false, err
		}
		before := len(f.Hosts)
		f.Hosts = slices.DeleteFunc(f.Hosts, func(h Host) bool { return h.Name == name })
		if len(f.Hosts) == before {
			return false, fmt.Errorf("host %q: %w", name, ErrNotFound)
		}
		return saveUnlocked(stateDir, f)
	})
}

func Update(stateDir, name string, fn func(*Container)) error {
	return modify(stateDir, name, func(h *Host) error {
		if h.Container == nil {
			return fmt.Errorf("host %q: %w", name, ErrNotFound)
		}
		c := *h.Container
		fn(&c)
		h.Container = &c
		return h.validate()
	})
}

// modifyLocal refuses writes to the local row's tools, secrets, or isolation on a chief-pinned node.
func modifyLocal(stateDir, name string, fn func(*Host) error) error {
	if name == Local {
		if err := chiefpin.Guard(stateDir); err != nil {
			return err
		}
	}
	return modify(stateDir, name, fn)
}

// modify applies fn to one host of hosts.json and saves. An unknown name wraps ErrNotFound.
func modify(stateDir, name string, fn func(*Host) error) error {
	return locked(stateDir, func() (bool, error) {
		f, err := Load(stateDir)
		if err != nil {
			return false, err
		}
		for i := range f.Hosts {
			if f.Hosts[i].Name != name {
				continue
			}
			if err := fn(&f.Hosts[i]); err != nil {
				return false, err
			}
			return saveUnlocked(stateDir, f)
		}
		return false, fmt.Errorf("host %q: %w", name, ErrNotFound)
	})
}

// SetNode applies fn to the node block of a kind node host, validates, then saves. An unknown name wraps ErrNotFound.
func SetNode(stateDir, name string, fn func(*Node)) error {
	return modify(stateDir, name, func(h *Host) error {
		if h.Kind != KindNode {
			return fmt.Errorf("host %q is not a node host", name)
		}
		var b Node
		if h.Node != nil {
			b = *h.Node
		}
		fn(&b)
		h.Node = &b
		return h.validate()
	})
}

func SetFacts(stateDir, name string, facts Facts) error {
	return modify(stateDir, name, func(h *Host) error {
		h.Facts = &facts
		return nil
	})
}

// PutTool records install details while preserving configurations, which only the config verbs edit.
// It reports whether it replaced a record of the same name.
func PutTool(stateDir, name string, t Tool) (updated bool, err error) {
	t.Configs, t.Default = nil, ""
	err = modifyLocal(stateDir, name, func(h *Host) error {
		for i := range h.Tools {
			if h.Tools[i].Name == t.Name {
				t.Configs, t.Default = h.Tools[i].Configs, h.Tools[i].Default
				h.Tools[i], updated = t, true
				return nil
			}
		}
		h.Tools = append(h.Tools, t)
		return nil
	})
	return updated, err
}

// RemoveTool drops a tool record. A tool that is not recorded wraps ErrNotFound.
func RemoveTool(stateDir, name, tool string) error {
	return modifyLocal(stateDir, name, func(h *Host) error {
		before := len(h.Tools)
		h.Tools = slices.DeleteFunc(h.Tools, func(t Tool) bool { return t.Name == tool })
		if len(h.Tools) == before {
			return fmt.Errorf("tool %q on host %q: %w", tool, name, ErrNotFound)
		}
		return nil
	})
}

// SecretBinding says a launch on the host gets the named secret, on descriptor 3 or in a variable.
type SecretBinding struct {
	Name    string `json:"name"`
	Deliver string `json:"deliver"`       // "fd" | "env"
	Env     string `json:"env,omitempty"` // Deliver "env" only
}

const (
	DeliverFD  = "fd"
	DeliverEnv = "env"
)

// Validate checks one binding by itself.
func (b SecretBinding) Validate() error {
	if err := secret.ValidName(b.Name); err != nil {
		return err
	}
	switch b.Deliver {
	case DeliverFD:
		if b.Env != "" {
			return fmt.Errorf("secret %q: env is set only when deliver is env", b.Name)
		}
	case DeliverEnv:
		if err := secret.ValidEnvName(b.Env); err != nil {
			return fmt.Errorf("secret %q: %w", b.Name, err)
		}
	default:
		return fmt.Errorf("secret %q: deliver %q is not fd or env", b.Name, b.Deliver)
	}
	return nil
}

func validateSecrets(host string, bindings []SecretBinding) error {
	names, envs, fds := map[string]bool{}, map[string]bool{}, 0
	for _, b := range bindings {
		if err := b.Validate(); err != nil {
			return fmt.Errorf("host %q: %w", host, err)
		}
		if names[b.Name] {
			return fmt.Errorf("host %q: secret %q is bound twice", host, b.Name)
		}
		names[b.Name] = true
		if b.Deliver == DeliverEnv {
			if envs[b.Env] {
				return fmt.Errorf("host %q: variable %s is set by two secrets", host, b.Env)
			}
			envs[b.Env] = true
		}
		if b.Deliver == DeliverFD {
			fds++
		}
	}
	if fds > 1 {
		return fmt.Errorf("host %q: at most one secret is delivered on a descriptor", host)
	}
	return nil
}

// SetSecrets binds several secrets in one write: the result is validated first, and a refusal
// writes nothing.
func SetSecrets(stateDir, name string, bs []SecretBinding) error {
	return modifyLocal(stateDir, name, func(h *Host) error {
		next := append([]SecretBinding(nil), h.Secrets...)
		for _, b := range bs {
			replaced := false
			for i := range next {
				if next[i].Name == b.Name {
					next[i], replaced = b, true
				}
			}
			if !replaced {
				next = append(next, b)
			}
		}
		if err := validateSecrets(name, next); err != nil {
			return err
		}
		h.Secrets = next
		return nil
	})
}

// DropSecret removes the binding of a secret from the host. A name that is not bound is no error.
func DropSecret(stateDir, name, secretName string) error {
	return modifyLocal(stateDir, name, func(h *Host) error {
		h.Secrets = slices.DeleteFunc(h.Secrets, func(b SecretBinding) bool { return b.Name == secretName })
		return nil
	})
}

type ConfigSecret struct {
	Secret string `json:"secret"`
	Env    string `json:"env"`
}

// ModelSource says where a start checks a model against the provider's list.
type ModelSource struct {
	Kind string `json:"kind"`          // openai or anthropic
	URL  string `json:"url,omitempty"` // the list's base; anthropic defaults to its own
}

type ConfigFile = protocol.ConfigFile

type ToolConfig struct {
	Files   []ConfigFile   `json:"files,omitempty"`
	Secrets []ConfigSecret `json:"secrets,omitempty"`
	Name    string         `json:"name"`
	Model   string         `json:"model,omitempty"`
	Args    []string       `json:"args,omitempty"`
	Env     []string       `json:"env,omitempty"`
	Models  *ModelSource   `json:"models,omitempty"`
}

func (t Tool) Config(name string) (ToolConfig, error) {
	if name == "" {
		name = t.Default
		if len(t.Configs) == 0 {
			return ToolConfig{}, nil
		}
	}
	for _, c := range t.Configs {
		if c.Name == name {
			return c, nil
		}
	}
	return ToolConfig{}, fmt.Errorf("tool %s has no configuration %s: %w", t.Name, name, ErrNotFound)
}

var configModelPattern = regexp.MustCompile(`^[A-Za-z0-9._:/@\[\]-]{1,128}$`)
var configEnvPattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)

var configFilePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func (c ToolConfig) Validate() error {
	if len(c.Files) > 8 {
		return fmt.Errorf("configuration %s: at most 8 files are allowed", c.Name)
	}
	seenFiles := map[string]bool{}
	total := 0
	for _, f := range c.Files {
		if !configFilePattern.MatchString(f.Name) {
			return fmt.Errorf("configuration %s: invalid file name %q", c.Name, f.Name)
		}
		if seenFiles[f.Name] {
			return fmt.Errorf("configuration %s: file %s is listed twice", c.Name, f.Name)
		}
		seenFiles[f.Name] = true
		if !utf8.ValidString(f.Content) || strings.ContainsRune(f.Content, 0) {
			return fmt.Errorf("configuration %s: file %s must be UTF-8 without NUL", c.Name, f.Name)
		}
		total += len(f.Content)
	}
	if total > 64<<10 {
		return fmt.Errorf("configuration %s: file content exceeds 64 KiB", c.Name)
	}
	envs := map[string]string{}
	for _, b := range c.Secrets {
		if err := (SecretBinding{Name: b.Secret, Deliver: DeliverEnv, Env: b.Env}).Validate(); err != nil {
			return err
		}
		if other, ok := envs[b.Env]; ok {
			return fmt.Errorf("secrets %s and %s are both bound to variable %s", other, b.Secret, b.Env)
		}
		envs[b.Env] = b.Secret
	}
	if err := ValidName(c.Name); err != nil {
		return err
	}
	if err := c.Models.validate(c); err != nil {
		return err
	}
	if c.Model != "" && (strings.HasPrefix(c.Model, "-") || !configModelPattern.MatchString(c.Model)) {
		return fmt.Errorf("invalid model %q", c.Model)
	}
	for _, entry := range c.Env {
		name, _, ok := strings.Cut(entry, "=")
		if len(c.Files) > 0 && name == "PI_CODING_AGENT_DIR" {
			return fmt.Errorf("configuration %s: files cannot be combined with PI_CODING_AGENT_DIR", c.Name)
		}
		if !ok || !configEnvPattern.MatchString(name) || strings.HasPrefix(name, "OP_") {
			return fmt.Errorf("configuration %s: invalid environment name %q; use NAME=value, not OP_*", c.Name, name)
		}
	}
	return nil
}

func validateConfigs(t Tool) error {
	seen := map[string]bool{}
	for _, c := range t.Configs {
		if len(c.Files) > 0 && t.Adapter != "pi-rpc" {
			return fmt.Errorf("--file needs a pi tool")
		}
		if t.Adapter == "terminal" && len(c.Secrets) > 0 {
			return fmt.Errorf("a terminal tool takes no secret")
		}
		if err := c.Validate(); err != nil {
			return err
		}
		if seen[c.Name] {
			return fmt.Errorf("configuration %s is listed twice", c.Name)
		}
		seen[c.Name] = true
	}
	if (len(t.Configs) > 0 && !seen[t.Default]) || (len(t.Configs) == 0 && t.Default != "") {
		return fmt.Errorf("default configuration %q does not exist", t.Default)
	}
	return nil
}

func modifyTool(stateDir, host, tool string, fn func(*Tool) error) error {
	return modifyLocal(stateDir, host, func(h *Host) error {
		for i := range h.Tools {
			if h.Tools[i].Name == tool {
				return fn(&h.Tools[i])
			}
		}
		return fmt.Errorf("tool %s is not installed on %s: %w", tool, host, ErrNotFound)
	})
}

func PutConfig(stateDir, host, tool string, c ToolConfig, makeDefault bool) (updated bool, err error) {
	if err = c.Validate(); err != nil {
		return false, err
	}
	// Only a save applies the https rule: a hand-edited record must still load, and a start refuses it.
	if c.Models != nil {
		if err := tools.CheckModelsURL(c.Models.Kind, c.Models.URL); err != nil {
			return false, fmt.Errorf("configuration %s: %w", c.Name, err)
		}
	}
	err = modifyTool(stateDir, host, tool, func(t *Tool) error {
		for i := range t.Configs {
			if t.Configs[i].Name == c.Name {
				t.Configs[i], updated = c, true
				break
			}
		}
		if !updated {
			t.Configs = append(t.Configs, c)
		}
		if makeDefault || len(t.Configs) == 1 {
			t.Default = c.Name
		}
		return nil
	})
	return updated, err
}

func RemoveConfig(stateDir, host, tool, config string) error {
	return modifyTool(stateDir, host, tool, func(t *Tool) error {
		if _, err := t.Config(config); err != nil || config == "" {
			return fmt.Errorf("tool %s has no configuration %s: %w", tool, config, ErrNotFound)
		}
		if t.Default == config && len(t.Configs) > 1 {
			for _, c := range t.Configs {
				if c.Name != config {
					return fmt.Errorf("configuration %s is the default; run: op tool config default %s %s", config, tool, c.Name)
				}
			}
		}
		t.Configs = slices.DeleteFunc(t.Configs, func(c ToolConfig) bool { return c.Name == config })
		if len(t.Configs) == 0 {
			t.Default = ""
		}
		return nil
	})
}

func SetDefault(stateDir, host, tool, config string) error {
	return modifyTool(stateDir, host, tool, func(t *Tool) error {
		if _, err := t.Config(config); err != nil || config == "" {
			return fmt.Errorf("tool %s has no configuration %s: %w", tool, config, ErrNotFound)
		}
		t.Default = config
		return nil
	})
}

func (m *ModelSource) validate(c ToolConfig) error {
	if m == nil {
		return nil
	}
	switch m.Kind {
	case "openai":
		if m.URL == "" {
			return fmt.Errorf("configuration %s: an openai models source needs a URL", c.Name)
		}
	case "anthropic":
		bound := false
		for _, b := range c.Secrets {
			bound = bound || b.Env == "ANTHROPIC_API_KEY"
		}
		if !bound {
			return fmt.Errorf("configuration %s: an anthropic models source needs a secret bound to ANTHROPIC_API_KEY in the same configuration", c.Name)
		}
	default:
		return fmt.Errorf("configuration %s: models source %q is not openai or anthropic", c.Name, m.Kind)
	}
	if m.URL != "" {
		u, err := url.Parse(m.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" {
			return fmt.Errorf("configuration %s: models URL %q is not an http or https URL without credentials or query", c.Name, m.URL)
		}
	}
	return nil
}

// bundleConfig is the part of the file a chief's bundle carries or serves: the local row's tools, configurations and
// secret bindings, and the secret bindings of each node and container row with the tools of each node row and of each
// container row the owner records tools on, which the node of that row pulls. A row with neither, and the tools of a
// worker or project container, are left out. A fact or a tailnet record is not part of it.
func bundleConfig(f File) string {
	type row struct {
		Name    string          `json:"name"`
		Tools   []Tool          `json:"tools,omitempty"`
		Secrets []SecretBinding `json:"secrets,omitempty"`
	}
	var rows []row
	for _, h := range f.Hosts {
		r := row{Name: h.Name, Tools: h.Tools, Secrets: h.Secrets}
		switch h.Kind {
		case KindLocal, KindNode:
		case KindContainer:
			// A worker or project container is made and removed by op itself; only a host the owner records tools on counts.
			if h.Container != nil && (h.Container.Project != "" || h.Container.Worker) {
				r.Tools = nil
			}
		default:
			continue
		}
		if h.Kind != KindLocal && len(r.Tools) == 0 && len(r.Secrets) == 0 {
			continue
		}
		rows = append(rows, r)
	}
	b, _ := json.Marshal(rows)
	return string(b)
}

// NewHostKey makes the key a container's host-side doors present as the hello token, and the hex SHA-256 of
// that key, which is all the container's own environment holds (OP_HOST_KEY_SHA256).
func NewHostKey() (key, sum string) {
	var b [32]byte
	rand.Read(b[:])
	key = hex.EncodeToString(b[:])
	h := sha256.Sum256([]byte(key))
	return key, hex.EncodeToString(h[:])
}

// SetIsolation records the minimum isolation and engines of a node or local host. The result is validated, and
// a refusal writes nothing.
func SetIsolation(stateDir, name string, iso Isolation) error {
	return modifyLocal(stateDir, name, func(h *Host) error {
		if h.Kind != KindLocal && h.Kind != KindNode {
			return fmt.Errorf("host %q is not a node host", name)
		}
		h.Isolation = &iso
		return nil
	})
}
