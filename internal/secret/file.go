package secret

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/atomicfile"
)

const (
	fileName           = "secrets.json"
	fileMode           = 0o600
	dirMode            = 0o700
	maxPathSecretBytes = 64 << 10
)

type record struct {
	Name       string     `json:"name"`
	Value      string     `json:"value,omitempty"`
	Path       string     `json:"path,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ReplacedAt *time.Time `json:"replaced_at"`
}

type document struct {
	Secrets []record `json:"secrets"`
}

type fileStore struct {
	dir, path string
	mu        sync.Mutex
}

// NewFileStore is the one Store implementation: a file at mode 0600 in stateDir. Only the
// program's main calls it.
func NewFileStore(stateDir string) Store {
	s := &fileStore{dir: stateDir}
	if stateDir != "" {
		s.path = filepath.Join(stateDir, fileName)
	}
	return s
}

func (s *fileStore) Get(name string) (string, error) {
	if ValidName(name) != nil {
		return "", ErrNotFound // the text of a name that is not a name is never quoted
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return "", err
	}
	for _, r := range doc.Secrets {
		if r.Name == name {
			if r.Path != "" {
				value, err := readPath(r.Path)
				if err != nil {
					return "", &PathReadError{Name: name, Path: r.Path, Err: err}
				}
				return value, nil
			}
			return r.Value, nil
		}
	}
	return "", fmt.Errorf("secret %q: %w", name, ErrNotFound)
}

func (s *fileStore) Put(name, value string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Second)
	replaced := false
	for i := range doc.Secrets {
		if doc.Secrets[i].Name == name {
			if doc.Secrets[i].Path != "" {
				return &PathReplaceError{Name: name}
			}
			doc.Secrets[i].Value, doc.Secrets[i].ReplacedAt = value, &now
			replaced = true
		}
	}
	if !replaced {
		doc.Secrets = append(doc.Secrets, record{Name: name, Value: value, CreatedAt: now})
	}
	return s.save(doc)
}

func (s *fileStore) AddPath(name, path string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	if !filepath.IsAbs(path) {
		return errors.New("a secret path must be absolute")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return err
	}
	for _, r := range doc.Secrets {
		if r.Name == name {
			return fmt.Errorf("secret %q: %w", name, ErrExists)
		}
	}
	if _, err := readPath(path); err != nil {
		return &PathReadError{Name: name, Path: path, Err: err}
	}
	doc.Secrets = append(doc.Secrets, record{Name: name, Path: path, CreatedAt: time.Now().UTC().Truncate(time.Second)})
	return s.save(doc)
}

// readPath reads and validates the file without changing its bytes.
func readPath(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("the path is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPathSecretBytes+1))
	if err != nil {
		return "", err
	}
	value := string(data)
	if err := ValidatePathValue(value); err != nil {
		return "", err
	}
	return value, nil
}

func ValidatePathValue(value string) error {
	switch {
	case value == "":
		return errors.New("the value is empty")
	case len(value) > maxPathSecretBytes:
		return errors.New("the value is longer than 64 KiB")
	case strings.IndexByte(value, 0) >= 0:
		return errors.New("the value holds a NUL byte")
	case !utf8.ValidString(value):
		return errors.New("the value is not UTF-8")
	}
	return nil
}

func (s *fileStore) Delete(name string) error {
	if ValidName(name) != nil {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return err
	}
	before := len(doc.Secrets)
	doc.Secrets = slices.DeleteFunc(doc.Secrets, func(r record) bool { return r.Name == name })
	if len(doc.Secrets) == before {
		return fmt.Errorf("secret %q: %w", name, ErrNotFound)
	}
	return s.save(doc)
}

func (s *fileStore) List() ([]Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return nil, err
	}
	out := make([]Info, 0, len(doc.Secrets))
	for _, r := range doc.Secrets {
		out = append(out, Info{Name: r.Name, Path: r.Path, CreatedAt: r.CreatedAt, ReplacedAt: r.ReplacedAt})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// load's errors never quote the file's content: a decode error is replaced by a fixed message.
func (s *fileStore) load() (document, error) {
	if s.path == "" {
		return document{}, &Error{Message: "cannot find the state folder: no home folder", Hint: "set HOME, then run the command again"}
	}
	info, err := os.Stat(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return document{}, nil
	}
	if err != nil {
		return document{}, fmt.Errorf("read the secret store %s: %w", s.path, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return document{}, &Error{
			Message: fmt.Sprintf("the secret store %s is open to other users (mode %04o)", s.path, info.Mode().Perm()),
			Hint:    "run: chmod 600 " + s.path,
		}
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return document{}, fmt.Errorf("read the secret store %s: %w", s.path, err)
	}
	broken := &Error{
		Message: fmt.Sprintf("the secret store %s is not valid", s.path),
		Hint:    "fix or remove the file, then add the secrets again",
	}
	var doc document
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return document{}, broken
	}
	if _, err := dec.Token(); err != io.EOF {
		return document{}, broken
	}
	seen := map[string]bool{}
	for _, r := range doc.Secrets {
		if ValidName(r.Name) != nil || seen[r.Name] || (r.Path != "" && (!filepath.IsAbs(r.Path) || r.Value != "")) {
			return document{}, broken
		}
		seen[r.Name] = true
	}
	return doc, nil
}

func (s *fileStore) save(doc document) error {
	if err := os.MkdirAll(s.dir, dirMode); err != nil {
		return fmt.Errorf("create %s: %w", s.dir, err)
	}
	if doc.Secrets == nil {
		doc.Secrets = []record{}
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return errors.New("encode the secret store")
	}
	return atomicfile.Write(s.path, append(data, '\n'), fileMode)
}

// WritePath replaces the file a path secret names with value. It follows symlinks, refuses a value that
// ValidatePathValue refuses, and writes atomically at mode 0600.
func WritePath(path, value string) error {
	if err := ValidatePathValue(value); err != nil {
		return err
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	return atomicfile.Write(target, []byte(value), fileMode)
}
