package chiefdir

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/hosts"
)

const recordFile = "chief.json"

type record struct {
	Dir    string `json:"dir"`
	Tool   string `json:"tool,omitempty"`
	Config string `json:"config,omitempty"`

	AssistantProject string `json:"assistant_project,omitempty"`
}

func recordPath(stateDir string) string { return filepath.Join(stateDir, recordFile) }

func readRecord(stateDir string) (record, bool, error) {
	path := recordPath(stateDir)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return record{}, false, nil
	}
	if err != nil {
		return record{}, false, fmt.Errorf("read %s: %w", path, err)
	}
	var r record
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return record{}, false, fmt.Errorf("%s: %w; valid keys are dir, tool, config and assistant_project", path, err)
	}
	if dec.More() {
		return record{}, false, fmt.Errorf("%s: more than one JSON document", path)
	}
	if !filepath.IsAbs(r.Dir) {
		return record{}, false, fmt.Errorf("%s: dir %q is not an absolute path", path, r.Dir)
	}
	if r.Tool != "" && !ValidTool(r.Tool) {
		return record{}, false, fmt.Errorf("%s: tool %q must be one of %s", path, r.Tool, strings.Join(Tools, ", "))
	}
	if r.Config != "" {
		if err := hosts.ValidName(r.Config); err != nil {
			return record{}, false, fmt.Errorf("%s: configuration %q: %v", path, r.Config, err)
		}
	}
	r.Dir = filepath.Clean(r.Dir)
	return r, true, nil
}

// Recorded is the chief folder in chief.json. ok is false when the file does not exist.
func Recorded(stateDir string) (dir string, ok bool, err error) {
	r, ok, err := readRecord(stateDir)
	if err != nil || !ok {
		return "", false, err
	}
	return r.Dir, true, nil
}

// IsChiefDir is true when the chief record names dir. Both sides compare with links resolved,
// else cleaned, as op start chief does. No record is false and no error.
func IsChiefDir(stateDir, dir string) (bool, error) {
	recorded, ok, err := Recorded(stateDir)
	if err != nil || !ok {
		return false, err
	}
	return resolved(recorded) == resolved(dir), nil
}

func resolved(dir string) string {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		return r
	}
	return filepath.Clean(dir)
}

// AssistantProject is the recorded assistant project; "" when chief.json is absent, names none, or cannot be read.
func AssistantProject(stateDir string) string {
	r, _, err := readRecord(stateDir)
	if err != nil {
		return ""
	}
	return r.AssistantProject
}

func saveRecord(stateDir string, r record) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return atomicfile.Write(recordPath(stateDir), append(b, '\n'), 0o600)
}
