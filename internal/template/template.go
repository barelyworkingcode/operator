package template

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/software"
)

const (
	DefaultFrom = "debian:trixie-slim"
	DefaultWork = "/work"
	fileMode    = 0o600
	dirMode     = 0o700
)

var (
	// ErrNotFound is container.ErrNotFound, so one check covers every not-found.
	ErrNotFound    = container.ErrNotFound
	ErrExists      = errors.New("already exists")
	ErrInvalidName = errors.New("invalid template name")
	ErrInvalid     = errors.New("invalid template")
)

var (
	nameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
	memoryRe = regexp.MustCompile(`^[0-9]+[kKmMgGtT]?$`)
)

// BuiltinWorkerSoftware is the software seeded in a new worker template.
var BuiltinWorkerSoftware = []string{"git", "claude", "codex", "pi", "gh"}

type Template struct {
	Name     string                     `json:"name"`
	From     string                     `json:"from"`
	Software []string                   `json:"software"`
	Aliases  map[string]software.Recipe `json:"aliases"`
	CPUs     int                        `json:"cpus"`
	Memory   string                     `json:"memory"`
	Work     string                     `json:"work"`
	Refresh  string                     `json:"refresh,omitempty"`
}

// UnmarshalJSON reads and drops the legacy mounts and prev_refresh keys an older template file recorded.
func (t *Template) UnmarshalJSON(data []byte) error {
	type alias Template
	var v struct {
		alias
		Mounts      json.RawMessage `json:"mounts"`
		PrevRefresh json.RawMessage `json:"prev_refresh"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return err
	}
	*t = Template(v.alias)
	return nil
}

func New(name string) Template {
	return Template{
		Name: name, From: DefaultFrom, Software: []string{},
		Aliases: map[string]software.Recipe{}, Work: DefaultWork,
	}
}

func ValidName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("%w %q: use a-z, 0-9 and -, up to 41 characters", ErrInvalidName, name)
	}
	return nil
}

func Dir(stateDir string) string { return filepath.Join(stateDir, "templates") }

func Path(stateDir, name string) string { return filepath.Join(Dir(stateDir), name+".json") }

func ContainerfilePath(stateDir, name string) string {
	return filepath.Join(Dir(stateDir), name+".Containerfile")
}

func (t Template) Validate() error {
	if err := ValidName(t.Name); err != nil {
		return err
	}
	if t.From == "" || strings.ContainsFunc(t.From, unicode.IsSpace) {
		return fmt.Errorf("%w: from %q must be an image reference", ErrInvalid, t.From)
	}
	if err := software.SafeInContainerfile(t.From); err != nil {
		return fmt.Errorf("%w: from %q: %w", ErrInvalid, t.From, err)
	}
	if t.Work != DefaultWork {
		return fmt.Errorf("%w: work must be %s in stage 1, not %q", ErrInvalid, DefaultWork, t.Work)
	}
	if t.CPUs < 0 {
		return fmt.Errorf("%w: cpus must not be negative", ErrInvalid)
	}
	if t.Memory != "" && !memoryRe.MatchString(t.Memory) {
		return fmt.Errorf("%w: memory %q must look like 4g or 512m", ErrInvalid, t.Memory)
	}
	for _, f := range []struct{ name, v string }{{"refresh", t.Refresh}} {
		if f.v == "" {
			continue
		}
		if err := software.SafeInContainerfile(f.v); err != nil {
			return fmt.Errorf("%w: %s %q: %w", ErrInvalid, f.name, f.v, err)
		}
		if strings.ContainsFunc(f.v, unicode.IsSpace) || strings.ContainsAny(f.v, "'\"\\") {
			return fmt.Errorf("%w: %s %q must not hold spaces, quotes or backslashes", ErrInvalid, f.name, f.v)
		}
	}
	for _, s := range t.Software {
		if err := software.ValidName(s); err != nil {
			return err
		}
	}
	return software.ValidateSet(t.Aliases)
}

// HasFloating reports whether t resolves at least one built-in floating software entry.
func HasFloating(stateDir string, t Template) (bool, error) {
	resolved, err := Resolve(stateDir, t)
	if err != nil {
		return false, err
	}
	for _, res := range resolved {
		if software.Floating(res) {
			return true, nil
		}
	}
	return false, nil
}

// MissingBuiltin returns the built-in software missing from a worker template.
func MissingBuiltin(t Template) []string {
	if t.Name != "worker" {
		return nil
	}
	var missing []string
	for _, name := range BuiltinWorkerSoftware {
		if !slices.Contains(t.Software, name) {
			missing = append(missing, name)
		}
	}
	return missing
}

// Load reads and strictly decodes a template, seeding worker when absent.
// Other missing templates wrap ErrNotFound; a bad file is a *software.FileError naming the file.
func Load(stateDir, name string) (Template, error) {
	if err := ValidName(name); err != nil {
		return Template{}, err
	}
	if all, err := pulled(stateDir); err != nil {
		return Template{}, err
	} else if all != nil {
		for _, t := range all {
			if t.Name == name {
				return normalized(t), nil
			}
		}
		return Template{}, fmt.Errorf("template %q: %w", name, ErrNotFound)
	}
	path := Path(stateDir, name)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && name == "worker" {
		t := New(name)
		t.Software = slices.Clone(BuiltinWorkerSoftware)
		t.CPUs, t.Memory = 4, "2g"
		if err := Create(stateDir, t); err != nil && !errors.Is(err, ErrExists) {
			return Template{}, err
		}
		data, err = os.ReadFile(path)
	}
	if errors.Is(err, os.ErrNotExist) {
		return Template{}, fmt.Errorf("template %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return Template{}, &software.FileError{Path: path, Err: err}
	}
	var t Template
	if err := software.DecodeStrict(data, &t); err != nil {
		return Template{}, &software.FileError{Path: path, Err: err}
	}
	if t.Name != name {
		return Template{}, &software.FileError{Path: path, Err: fmt.Errorf("name %q does not match the file name", t.Name)}
	}
	t = normalized(t)
	if err := t.Validate(); err != nil {
		return Template{}, &software.FileError{Path: path, Err: err}
	}
	return t, nil
}

func Exists(stateDir, name string) (bool, error) {
	if all, err := pulled(stateDir); err != nil || all != nil {
		for _, t := range all {
			if t.Name == name {
				return true, nil
			}
		}
		return false, err
	}
	_, err := os.Stat(Path(stateDir, name))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func Create(stateDir string, t Template) error {
	if err := ValidName(t.Name); err != nil {
		return err
	}
	ok, err := Exists(stateDir, t.Name)
	if err != nil {
		return err
	}
	if ok {
		return fmt.Errorf("template %q: %w", t.Name, ErrExists)
	}
	return Save(stateDir, t)
}

// Save writes nothing when generation fails.
func Save(stateDir string, t Template) error {
	if err := chiefpin.Guard(stateDir); err != nil {
		return err
	}
	if err := t.Validate(); err != nil {
		return err
	}
	cf, err := Containerfile(stateDir, t, HostArch())
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(Dir(stateDir), dirMode); err != nil {
		return fmt.Errorf("create %s: %w", Dir(stateDir), err)
	}
	if err := atomicfile.Write(ContainerfilePath(stateDir, t.Name), []byte(cf), fileMode); err != nil {
		return err
	}
	if err := atomicfile.Write(Path(stateDir, t.Name), data, fileMode); err != nil {
		return err
	}
	chiefpin.Changed()
	return nil
}

func List(stateDir string) ([]string, error) {
	if all, err := pulled(stateDir); err != nil || all != nil {
		names := []string{}
		for _, t := range all {
			names = append(names, t.Name)
		}
		sort.Strings(names)
		return names, err
	}
	entries, err := os.ReadDir(Dir(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, e := range entries {
		n, ok := strings.CutSuffix(e.Name(), ".json")
		if ok && !e.IsDir() && ValidName(n) == nil {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names, nil
}

func Resolve(stateDir string, t Template) ([]software.Resolved, error) {
	user, err := software.LoadUser(stateDir)
	if err != nil {
		return nil, err
	}
	out := make([]software.Resolved, 0, len(t.Software))
	for _, name := range t.Software {
		r, err := software.ResolveIn(name, t.Aliases, user)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func Recipe(t Template) string {
	data, _ := json.Marshal(t)
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])[:12]
}

func Revision(t Template, containerfile string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\ncpus=%d\nmemory=%s\nwork=%s\n", containerfile, t.CPUs, t.Memory, t.Work)
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// NodeState is what the last update left on one node: state is updated, skipped, behind or failed.
type NodeState struct {
	Node    string `json:"node"`
	State   string `json:"state"`
	Recipe  string `json:"recipe"`
	BuiltAt string `json:"built_at"`
}

func nodesPath(stateDir, name string) string {
	return filepath.Join(Dir(stateDir), name+".nodes.json")
}

// SaveNodes records the per-node result of an update on the chief's node.
func SaveNodes(stateDir, name string, nodes []NodeState) error {
	data, err := json.MarshalIndent(struct {
		Nodes []NodeState `json:"nodes"`
	}{nodes}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(Dir(stateDir), dirMode); err != nil {
		return fmt.Errorf("create %s: %w", Dir(stateDir), err)
	}
	return atomicfile.Write(nodesPath(stateDir, name), append(data, '\n'), fileMode)
}

// LoadNodes reads the last update's per-node result; none yet is an empty list.
func LoadNodes(stateDir, name string) ([]NodeState, error) {
	data, err := os.ReadFile(nodesPath(stateDir, name))
	if errors.Is(err, os.ErrNotExist) {
		return []NodeState{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f struct {
		Nodes []NodeState `json:"nodes"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("read %s: %w", nodesPath(stateDir, name), err)
	}
	if f.Nodes == nil {
		f.Nodes = []NodeState{}
	}
	return f.Nodes, nil
}

func Image(name, revision string) string { return ImagePrefix(name) + revision }

// ImagePrefix starts the reference of every revision of a template's image.
func ImagePrefix(name string) string { return "op-" + name + ":" }

// Remove deletes the template's files and returns the paths it removed. A file
// that is already gone is skipped. The .json goes last, so a failure leaves a
// template that Load still finds and destroy can retry.
func Remove(stateDir, name string) ([]string, error) {
	if err := chiefpin.Guard(stateDir); err != nil {
		return nil, err
	}
	if err := ValidName(name); err != nil {
		return nil, err
	}
	removed := []string{}
	for _, p := range []string{BuildLogPath(stateDir, name), nodesPath(stateDir, name), ContainerfilePath(stateDir, name), Path(stateDir, name)} {
		err := os.Remove(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return removed, err
		}
		removed = append(removed, p)
	}
	chiefpin.Changed()
	return removed, nil
}

// pulled is the chief's templates on a pinned node, and nil when the node is not pinned. When the chief
// holds no worker template the built-in one is added in memory, as an unpinned node seeds it, and never written.
func pulled(stateDir string) ([]Template, error) {
	b, err := chiefpin.Current(stateDir)
	if err != nil || b == nil {
		return nil, err
	}
	all := []Template{}
	if len(b.Templates) > 0 && string(b.Templates) != "null" {
		if err := json.Unmarshal(b.Templates, &all); err != nil {
			return nil, fmt.Errorf("the chief's templates: %w", err)
		}
	}
	if !slices.ContainsFunc(all, func(t Template) bool { return t.Name == "worker" }) {
		w := New("worker")
		w.Software = slices.Clone(BuiltinWorkerSoftware)
		w.CPUs, w.Memory = 4, "2g"
		all = append(all, w)
	}
	return all, nil
}

func normalized(t Template) Template {
	if t.Software == nil {
		t.Software = []string{}
	}
	if t.Aliases == nil {
		t.Aliases = map[string]software.Recipe{}
	}
	return t
}
