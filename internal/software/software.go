package software

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/chiefpin"
)

const (
	KindApt     = "apt"
	KindTarball = "tarball"
	KindScript  = "script"
	KindCommand = "command"

	SourceTemplate   = "template"
	SourceUser       = "user"
	SourceBuiltin    = "builtin"
	SourceAptDefault = "apt-default"
)

// floatingBuiltins is the fixed allowlist of built-in frontier-lab tools that may float on
// `op template update`. Third-party, user, and template alias recipes stay pinned.
var floatingBuiltins = map[string]bool{
	"claude": true,
	"codex":  true,
	"agy":    true,
}

// Floating reports whether res is a built-in floating tool.
// A user or template override of the same name is treated as pinned.
func Floating(res Resolved) bool {
	return res.Source == SourceBuiltin && floatingBuiltins[res.Name]
}

var ErrInvalidName = errors.New("invalid software name")
var ErrInvalidRecipe = errors.New("invalid recipe")

// ErrUnsafe marks a string that could break the generated Containerfile. It is
// a usage error even when the string sits in a file, because no hand edit of
// the file is meant to carry one.
var ErrUnsafe = errors.New("unsafe in a Containerfile")

// FileError names a file that failed to parse or validate. Callers map it to
// exit code 1 with a hint to fix the file.
type FileError struct {
	Path string
	Err  error
}

func (e *FileError) Error() string { return fmt.Sprintf("%s: %v", e.Path, e.Err) }
func (e *FileError) Unwrap() error { return e.Err }

type Recipe struct {
	Kind     string            `json:"kind"`
	Packages []string          `json:"packages,omitempty"`
	URL      string            `json:"url,omitempty"`
	Version  string            `json:"version,omitempty"`
	Arch     map[string]string `json:"arch,omitempty"`
	Dir      string            `json:"dir,omitempty"`
	Strip    int               `json:"strip,omitempty"`
	Shell    string            `json:"shell,omitempty"`
	Run      string            `json:"run,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Requires []string          `json:"requires,omitempty"`
	Path     []string          `json:"path,omitempty"`
	Check    string            `json:"check"`
}

type Resolved struct {
	Name   string
	Source string
	Recipe Recipe
}

type file struct {
	Software map[string]Recipe `json:"software"`
}

//go:embed builtin.json
var builtinData []byte

func ValidName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: empty", ErrInvalidName)
	}
	for i, r := range name {
		ok := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || (i > 0 && (r == '.' || r == '+' || r == '-'))
		if !ok {
			return fmt.Errorf("%w %q: use a-z, 0-9, . + - and start with a letter or digit", ErrInvalidName, name)
		}
	}
	return nil
}

func noLine(field, v string) error {
	if strings.ContainsAny(v, "\r\n\x00") {
		return fmt.Errorf("%w: %s holds a line break or NUL", ErrInvalidRecipe, field)
	}
	return nil
}

// SafeInContainerfile reports why v cannot be written into a Containerfile
// line without changing what the line does. The check text is exempt: it is
// shell the person wrote, and noLine covers its line breaks.
func SafeInContainerfile(v string) error {
	switch {
	case strings.ContainsAny(v, "\r\n\x00"):
		return fmt.Errorf("%w: holds a line break or NUL", ErrUnsafe)
	case strings.Contains(v, "`"):
		return fmt.Errorf("%w: holds a backtick", ErrUnsafe)
	case strings.Contains(v, "$("):
		return fmt.Errorf("%w: holds $(", ErrUnsafe)
	case strings.HasSuffix(v, "\\"):
		return fmt.Errorf("%w: ends with a backslash", ErrUnsafe)
	}
	return nil
}

func (r Recipe) Validate() error {
	switch r.Kind {
	case KindApt:
		if len(r.Packages) == 0 {
			return fmt.Errorf("%w: apt recipe needs packages", ErrInvalidRecipe)
		}
	case KindTarball:
		if !strings.HasPrefix(r.URL, "https://") {
			return fmt.Errorf("%w: tarball recipe needs an https url", ErrInvalidRecipe)
		}
		if !strings.HasPrefix(r.Dir, "/") {
			return fmt.Errorf("%w: tarball recipe needs an absolute dir", ErrInvalidRecipe)
		}
		if r.Strip < 0 {
			return fmt.Errorf("%w: strip must not be negative", ErrInvalidRecipe)
		}
	case KindScript:
		if !strings.HasPrefix(r.URL, "https://") {
			return fmt.Errorf("%w: script recipe needs an https url", ErrInvalidRecipe)
		}
		if err := ValidName(r.ShellOrDefault()); err != nil {
			return fmt.Errorf("%w: shell: %v", ErrInvalidRecipe, err)
		}
	case KindCommand:
		if strings.TrimSpace(r.Run) == "" {
			return fmt.Errorf("%w: command recipe needs run", ErrInvalidRecipe)
		}
		if err := noLine("run", r.Run); err != nil {
			return err
		}
		if r.Dir != "" && !strings.HasPrefix(r.Dir, "/") {
			return fmt.Errorf("%w: command recipe dir must be absolute", ErrInvalidRecipe)
		}
	default:
		return fmt.Errorf("%w: kind must be apt, tarball, script or command, got %q", ErrInvalidRecipe, r.Kind)
	}
	if strings.TrimSpace(r.Check) == "" {
		return fmt.Errorf("%w: check is required", ErrInvalidRecipe)
	}
	for _, p := range append(append([]string{}, r.Packages...), r.Requires...) {
		if err := ValidName(p); err != nil {
			return fmt.Errorf("%w: package: %v", ErrInvalidRecipe, err)
		}
	}
	for _, p := range r.Path {
		if err := SafeInContainerfile(p); err != nil {
			return fmt.Errorf("%w: path entry %q: %w", ErrInvalidRecipe, p, err)
		}
		if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, " \t\r\n:$\"'\\") {
			return fmt.Errorf("%w: path entry %q must be absolute with no space, colon or quote", ErrInvalidRecipe, p)
		}
	}
	for field, v := range map[string]string{"url": r.URL, "version": r.Version, "dir": r.Dir, "check": r.Check} {
		if err := noLine(field, v); err != nil {
			return err
		}
		if field == "check" {
			continue
		}
		if err := SafeInContainerfile(v); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalidRecipe, field, err)
		}
		if strings.ContainsAny(v, " \t") {
			return fmt.Errorf("%w: %s holds a space", ErrInvalidRecipe, field)
		}
	}
	for k, v := range r.Env {
		if err := ValidEnvName(k); err != nil {
			return fmt.Errorf("%w: env: %v", ErrInvalidRecipe, err)
		}
		if err := SafeInContainerfile(v); err != nil || v == "" || strings.ContainsAny(v, " \t'\"\\$") {
			return fmt.Errorf("%w: env %s must be non-empty with no space, quote, backslash or $", ErrInvalidRecipe, k)
		}
	}
	for k, v := range r.Arch {
		if err := SafeInContainerfile(k + v); err != nil {
			return fmt.Errorf("%w: arch table: %w", ErrInvalidRecipe, err)
		}
		if strings.ContainsAny(k+v, " \t\r\n'\"") {
			return fmt.Errorf("%w: arch table holds a bad character", ErrInvalidRecipe)
		}
	}
	return nil
}

// ValidEnvName accepts A-Z, 0-9 and _ , starting with a letter or _.
func ValidEnvName(k string) error {
	for i, c := range k {
		if !(c >= 'A' && c <= 'Z' || c == '_' || i > 0 && c >= '0' && c <= '9') {
			return fmt.Errorf("bad variable name %q", k)
		}
	}
	if k == "" {
		return errors.New("empty variable name")
	}
	return nil
}

func (r Recipe) ShellOrDefault() string {
	if r.Shell == "" {
		return "bash"
	}
	return r.Shell
}

func ValidateSet(m map[string]Recipe) error {
	for name, r := range m {
		if err := ValidName(name); err != nil {
			return err
		}
		if err := r.Validate(); err != nil {
			return fmt.Errorf("recipe %q: %w", name, err)
		}
	}
	return nil
}

func DecodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected data after the JSON document")
	}
	return nil
}

func parse(data []byte) (map[string]Recipe, error) {
	var f file
	if err := DecodeStrict(data, &f); err != nil {
		return nil, err
	}
	if err := ValidateSet(f.Software); err != nil {
		return nil, err
	}
	return f.Software, nil
}

func Builtins() map[string]Recipe {
	m, err := parse(builtinData)
	if err != nil {
		panic("software: built-in recipes: " + err.Error())
	}
	return m
}

func UserPath(stateDir string) string { return filepath.Join(stateDir, "software.json") }

func LoadUser(stateDir string) (map[string]Recipe, error) {
	path := UserPath(stateDir)
	b, err := chiefpin.Current(stateDir)
	if err != nil {
		return nil, &FileError{Path: path, Err: err}
	}
	var data []byte
	if b != nil {
		// A pinned node takes the recipes from the chief's copy and ignores its own file.
		if len(b.Software) == 0 || string(b.Software) == "null" {
			return nil, nil
		}
		path, data = "the chief's software.json", b.Software
	} else {
		data, err = os.ReadFile(path)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, &FileError{Path: path, Err: err}
	}
	m, err := parse(data)
	if err != nil {
		return nil, &FileError{Path: path, Err: err}
	}
	return m, nil
}

func ResolveIn(name string, aliases, user map[string]Recipe) (Resolved, error) {
	if err := ValidName(name); err != nil {
		return Resolved{}, err
	}
	if r, ok := aliases[name]; ok {
		return Resolved{name, SourceTemplate, r}, nil
	}
	if r, ok := user[name]; ok {
		return Resolved{name, SourceUser, r}, nil
	}
	if r, ok := Builtins()[name]; ok {
		return Resolved{name, SourceBuiltin, r}, nil
	}
	return Resolved{name, SourceAptDefault, Recipe{
		Kind: KindApt, Packages: []string{name}, Check: "dpkg -s " + name + " >/dev/null",
	}}, nil
}
