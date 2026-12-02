package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
)

const fileVersion = 1

// FileName is the registry file in the node's state folder.
const FileName = "services.json"

type fileDoc struct {
	Version  int     `json:"version"`
	Services []Entry `json:"services"`
}

// Store is the node's services.json. It reads the file on every call, so a hand edit shows at once.
type Store struct {
	path string
	mu   sync.Mutex // one writer at a time inside this process
}

func NewStore(stateDir string) *Store { return &Store{path: filepath.Join(stateDir, FileName)} }

func (s *Store) Path() string { return s.path }

// read returns every entry in the file, including those this build does not run, so a rewrite keeps them.
func (s *Store) read() ([]Entry, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", s.path, err)
	}
	var d fileDoc
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("%s does not parse: %w", s.path, err)
	}
	if d.Version != fileVersion {
		return nil, fmt.Errorf("%s has version %d; this op reads version %d", s.path, d.Version, fileVersion)
	}
	return d.Services, nil
}

// Load returns the entries this build runs. A missing file is no entries; an unparsable one is an error.
func (s *Store) Load() ([]Entry, error) {
	all, err := s.read()
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, e := range all {
		e = e.WithDefaults()
		if e.Supported() {
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *Store) Find(iface string) (Entry, bool, error) {
	list, err := s.Load()
	if err != nil {
		return Entry{}, false, err
	}
	for _, e := range list {
		if e.Interface == iface {
			return e, true, nil
		}
	}
	return Entry{}, false, nil
}

// Put stores the entry, replacing the one for the same interface. It refuses to write over a file that does not parse.
func (s *Store) Put(e Entry) (updated bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return false, err
	}
	if e.AddedAt.IsZero() {
		e.AddedAt = time.Now().UTC().Truncate(time.Second)
	}
	for i := range all {
		if all[i].Interface == e.Interface {
			all[i], updated = e, true
		}
	}
	if !updated {
		all = append(all, e)
	}
	return updated, s.write(all)
}

func (s *Store) Remove(iface string) (removed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return false, err
	}
	kept := all[:0:0]
	for _, e := range all {
		if e.Interface == iface {
			removed = true
			continue
		}
		kept = append(kept, e)
	}
	if !removed {
		return false, nil
	}
	return true, s.write(kept)
}

func (s *Store) write(entries []Entry) error {
	if entries == nil {
		entries = []Entry{}
	}
	return atomicfile.WriteJSON(s.path, fileDoc{Version: fileVersion, Services: entries}, 0o600)
}
