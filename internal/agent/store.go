package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"barelyworkingcode/operator/internal/chiefdir"
)

const agentsFolder = "agents"

// SourceChief marks an agent read from the chief folder.
const SourceChief = "chief"

// Store resolves agents from the chief folder and the custom folders in a node's state folder, in that
// order. Folders are read and validated on every call, so an edit takes effect at the next launch.
type Store struct{ agentsDir, stateDir string }

func Open(stateDir string) *Store {
	return &Store{agentsDir: filepath.Join(stateDir, agentsFolder), stateDir: stateDir}
}

// Dir is the node's custom folder of one agent.
func (s *Store) Dir(name string) string { return filepath.Join(s.agentsDir, name) }

// chiefAgentsDir is <chief folder>/agents, read from the chief record on every call. ok is false when no
// chief folder is recorded or it has no agents folder. A link or a file at agents is an error.
func (s *Store) chiefAgentsDir() (dir string, ok bool, err error) {
	chief, ok, err := chiefdir.Recorded(s.stateDir)
	if err != nil || !ok {
		return "", false, err
	}
	dir = filepath.Join(chief, agentsFolder)
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", false, nil
	case err != nil:
		return "", false, fmt.Errorf("read %s: %w", dir, err)
	case fi.Mode()&fs.ModeSymlink != 0:
		return "", false, fmt.Errorf("%s is a link; op reads nothing through a link", dir)
	case !fi.IsDir():
		return "", false, fmt.Errorf("%s is not a folder", dir)
	}
	return dir, true, nil
}

// Resolve returns agents/<name>/ from the chief folder, else the node's folder. A folder that is invalid is
// a *DefinitionError and never falls back to the next source. An unknown name is a *NotFoundError.
func (s *Store) Resolve(name string) (Snapshot, error) {
	if ValidName(name) != nil {
		return Snapshot{}, &NotFoundError{Name: name}
	}
	chief, ok, err := s.chiefAgentsDir()
	if err != nil {
		return Snapshot{}, err
	}
	if ok {
		snap, err := s.readFolder(filepath.Join(chief, name), name, SourceChief)
		if !errors.Is(err, fs.ErrNotExist) {
			return snap, err
		}
	}
	snap, err := s.readFolder(s.Dir(name), name, SourceCustom)
	if errors.Is(err, fs.ErrNotExist) {
		return Snapshot{}, &NotFoundError{Name: name}
	}
	return snap, err
}

// readFolder reads and verifies dir as agent name. A missing folder returns an error wrapping fs.ErrNotExist.
// A chief definition error names the agent "<name> (chief)".
func (s *Store) readFolder(dir, name, source string) (Snapshot, error) {
	files, err := ReadFolder(dir)
	if err == nil {
		snap := Snapshot{Name: name, Revision: Revision(files), Source: source, Files: files}
		if err = snap.Verify(); err == nil {
			return snap, nil
		}
	}
	var de *DefinitionError
	switch {
	case errors.As(err, &de):
		if source == SourceChief {
			c := *de
			c.Name = name + " (chief)"
			return Snapshot{}, &c
		}
		return Snapshot{}, err
	case errors.Is(err, fs.ErrNotExist):
		return Snapshot{}, err
	}
	return Snapshot{}, defErr(name, ".", "cannot read the folder: %v", err)
}

// List returns every agent by name, node then chief; a later source overwrites an earlier one.
// An invalid folder is listed with Invalid set: never hidden and never replaced by the agent of its name in
// an earlier source. A folder whose name starts with '.' and a file are ignored.
func (s *Store) List() ([]Entry, error) {
	byName := map[string]Entry{}
	if err := s.listFolder(s.agentsDir, SourceCustom, byName); err != nil {
		return nil, err
	}
	chief, ok, err := s.chiefAgentsDir()
	if err != nil {
		return nil, err
	}
	if ok {
		if err := s.listFolder(chief, SourceChief, byName); err != nil {
			return nil, err
		}
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]Entry, 0, len(names))
	for _, n := range names {
		out = append(out, byName[n])
	}
	return out, nil
}

func (s *Store) listFolder(root, source string, byName map[string]Entry) error {
	dirs, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", root, err)
	}
	for _, d := range dirs {
		n := d.Name()
		if strings.HasPrefix(n, ".") || d.Type().IsRegular() {
			continue
		}
		if err := ValidName(n); err != nil {
			byName[n] = Entry{Name: n, Source: source, Invalid: err.Error()}
			continue
		}
		snap, err := s.readFolder(filepath.Join(root, n), n, source)
		var de *DefinitionError
		switch {
		case errors.As(err, &de):
			byName[n] = Entry{Name: n, Source: source, Invalid: de.Error()}
		case err != nil:
			return err
		default:
			byName[n] = entryOf(snap)
		}
	}
	return nil
}

func entryOf(s Snapshot) Entry {
	meta, _, _ := Parse(s.Files) // the snapshot passed Verify
	return Entry{Name: s.Name, Description: meta.Description, Source: s.Source, Revision: s.Revision}
}
