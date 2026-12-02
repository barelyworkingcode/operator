// Package workers reads how a node runs its workers.
package workers

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/template"
)

type Mode string

const (
	Host      Mode = "host"
	Container Mode = "container"
	VM        Mode = "vm"
)

func (m Mode) Contained() bool { return m == Container || m == VM }

// Stronger reports whether m isolates more than other (host < container < vm).
func (m Mode) Stronger(other Mode) bool { return m.rank() > other.rank() }

func (m Mode) rank() int {
	switch m {
	case Host:
		return 0
	case Container:
		return 1
	case VM:
		return 2
	default:
		return -1
	}
}

// File is the setting file in the node's state folder.
const File = "workers.json"

type Setting struct {
	Template string
}

// ErrNoRecord is Read's answer for a node whose row holds no isolation record.
var ErrNoRecord = errors.New("this node has no isolation record; on the chief: op node set <name> --isolation host|container|vm --offers container=<engine>,vm=<engine>")

// Read returns this node's minimum isolation: the minimum of its record, the local row of hosts.json (on a pinned
// node, the row the chief sent), or Host in a guest (OP_CONTAINER=1). A node with no record gets ErrNoRecord.
func Read(stateDir string) (Mode, error) {
	iso, err := Record(stateDir)
	if err != nil {
		return "", err
	}
	if iso == nil {
		return Host, nil
	}
	return valid(iso.Minimum, "isolation record")
}

// Record is this node's isolation record, nil in a guest (OP_CONTAINER=1). A node with none gets ErrNoRecord.
func Record(stateDir string) (*hosts.Isolation, error) {
	if os.Getenv("OP_CONTAINER") == "1" {
		return nil, nil
	}
	f, err := hosts.Load(stateDir)
	if err != nil {
		return nil, err
	}
	if local, _ := f.Find(hosts.Local); local.Isolation != nil {
		return local.Isolation, nil
	}
	return nil, ErrNoRecord
}

func ReadSetting(stateDir string) (Setting, error) {
	setting, err := readSettings(stateDir)
	if err != nil {
		return Setting{}, err
	}
	path := filepath.Join(stateDir, File)
	tmpl := setting.Template
	if _, pinned, err := chiefpin.Pinned(stateDir); err != nil {
		return Setting{}, err
	} else if pinned {
		b, err := chiefpin.Current(stateDir)
		if err != nil {
			return Setting{}, err
		}
		tmpl = ""
		if b != nil {
			tmpl = b.WorkerTemplate
		}
	}
	if tmpl != "" {
		if err := template.ValidName(tmpl); err != nil {
			return Setting{}, fmt.Errorf("%s: template: %w", path, err)
		}
	}
	return Setting{Template: tmpl}, nil
}

type settings struct {
	WorkDir  string `json:"workdir"`
	Template string `json:"template"`
}

// readSettings reads this node's own workers.json.
func readSettings(stateDir string) (settings, error) {
	path := filepath.Join(stateDir, File)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return settings{}, nil
	}
	if err != nil {
		return settings{}, fmt.Errorf("read %s: %w", path, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return settings{}, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	if fields == nil {
		return settings{}, fmt.Errorf("%s must contain a JSON object", path)
	}
	for key := range fields {
		switch key {
		case "workdir", "template", "mode", "offers", "keep_days", "keep": // mode, offers, keep and keep_days are legacy and ignored
		default:
			return settings{}, fmt.Errorf("%s has an unknown key %q", path, key)
		}
	}
	var setting settings
	if err := json.Unmarshal(data, &setting); err != nil {
		return settings{}, fmt.Errorf("%s is invalid: %w", path, err)
	}
	return setting, nil
}

// WorkDir returns the node's directory for project Git checkouts (~/op by default).
func WorkDir(stateDir string) (string, error) {
	setting, err := readSettings(stateDir)
	if err != nil {
		return "", err
	}
	return ResolveWorkDir(setting.WorkDir)
}

// ResolveWorkDir expands a work dir setting (empty means ~/op) to a clean absolute path.
func ResolveWorkDir(raw string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if raw == "" {
		return filepath.Join(home, "op"), nil
	}
	dir, err := project.ExpandDir(home, raw)
	if err != nil || !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%s workdir must be an absolute path, ~ or ~/folder", File)
	}
	return filepath.Clean(dir), nil
}

// SetWorkDir stores dir as typed under "workdir", keeping every other key, and returns the previous resolved work dir.
func SetWorkDir(stateDir, dir string) (previous string, err error) {
	if previous, err = WorkDir(stateDir); err != nil {
		return "", err
	}
	path := filepath.Join(stateDir, File)
	fields := map[string]json.RawMessage{}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &fields); err != nil {
			return "", err
		}
	}
	quoted, err := json.Marshal(dir)
	if err != nil {
		return "", err
	}
	fields["workdir"] = quoted
	return previous, atomicfile.WriteJSON(path, fields, 0o600)
}

// ResolveProject returns the stronger of the node's mode and the project's mode, and names
// the project only when its setting is strictly stronger than the node's.
func ResolveProject(stateDir, home, dir, name string) (Mode, string, error) {
	nodeMode, err := Read(stateDir)
	if err != nil {
		return "", "", err
	}
	if dir == "" && name == "" {
		return nodeMode, "", nil
	}
	f, err := project.Load(stateDir)
	if err != nil {
		return "", "", err
	}
	var p project.Project
	if name != "" {
		p, _ = f.Find(name)
	}
	if p.Workers == "" && dir != "" {
		p, _ = f.ForDir(home, dir)
	}
	if p.Workers != "" {
		projMode, err := valid(p.Workers, "project "+p.Name)
		if err != nil {
			return "", "", err
		}
		if projMode.Stronger(nodeMode) {
			return projMode, p.Name, nil
		}
	}
	return nodeMode, "", nil
}

// Check is readSettings' error only; node up calls it so a bad file stops the start.
func Check(stateDir string) error {
	_, err := readSettings(stateDir)
	return err
}

// Valid checks that v is host, container or vm.
func Valid(v string) (Mode, error) {
	switch m := Mode(v); m {
	case Host, Container, VM:
		return m, nil
	}
	return "", fmt.Errorf("workers mode %q is not host, container or vm", v)
}

func valid(v, source string) (Mode, error) {
	m, err := Valid(v)
	if err != nil {
		return "", fmt.Errorf("%s: %w", source, err)
	}
	return m, nil
}
