// Package agent holds the named agents: Markdown instructions a session can be started with. Agents live
// in the chief folder or the node's state folder. The package imports nothing from session, cli or protocol.
package agent

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const FormatVersion = 1

const (
	MaxFiles            = 16
	MaxFileBytes        = 64 << 10
	MaxTotalBytes       = 256 << 10
	MaxDescriptionBytes = 200
)

const SourceCustom = "custom"

// DefinitionFile is the one file every agent folder holds.
const DefinitionFile = "agent.md"

const (
	maxNameLen  = 32
	maxSegments = 4
)

// File is one file of an agent. Data is base64 on the wire.
type File struct {
	Path string `json:"path"`
	Data []byte `json:"data"`
}

// Snapshot is an agent as a launch would use it. Source is informational and not hashed.
type Snapshot struct {
	Name     string `json:"name"`
	Revision string `json:"revision"`
	Source   string `json:"source"`
	Files    []File `json:"files"`
}

type Meta struct {
	Name, Description string
	Format            int
}

type Entry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Revision    string `json:"revision"`
	Invalid     string `json:"invalid,omitempty"`
}

// DefinitionError says which file of which agent is invalid, and why.
type DefinitionError struct{ Name, File, Reason string }

func (e *DefinitionError) Error() string {
	return "agent " + e.Name + ": " + e.File + ": " + e.Reason
}

type NotFoundError struct{ Name string }

func (e *NotFoundError) Error() string { return "agent " + e.Name + " not found" }

func defErr(name, file, format string, args ...any) *DefinitionError {
	return &DefinitionError{Name: name, File: file, Reason: fmt.Sprintf(format, args...)}
}

var deviceNames = func() map[string]bool {
	m := map[string]bool{"con": true, "prn": true, "aux": true, "nul": true}
	for i := 1; i <= 9; i++ {
		m["com"+strconv.Itoa(i)] = true
		m["lpt"+strconv.Itoa(i)] = true
	}
	return m
}()

// ValidName checks a name against D5: ^[a-z][a-z0-9-]{0,31}$, no trailing "-", not a Windows device name.
func ValidName(name string) error {
	if name == "" || len(name) > maxNameLen {
		return fmt.Errorf("agent name %q: use 1 to %d characters", name, maxNameLen)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z':
		case i > 0 && (c >= '0' && c <= '9' || c == '-'):
		default:
			return fmt.Errorf("agent name %q: start with a letter a-z, then use a-z, 0-9 and -", name)
		}
	}
	if name[len(name)-1] == '-' {
		return fmt.Errorf("agent name %q: must not end with -", name)
	}
	if deviceNames[name] {
		return fmt.Errorf("agent name %q: a Windows device name", name)
	}
	return nil
}

// ValidPath checks a supporting-file path against D5. Case collisions between two paths are checked where
// the set is known.
func ValidPath(p string) error {
	if p == "" {
		return fmt.Errorf("empty path")
	}
	segs := strings.Split(p, "/")
	if len(segs) > maxSegments {
		return fmt.Errorf("path %q: more than %d segments", p, maxSegments)
	}
	for _, s := range segs {
		if s == "" || s[0] == '.' {
			return fmt.Errorf("path %q: a segment is empty or starts with a dot", p)
		}
		if s[len(s)-1] == '.' {
			return fmt.Errorf("path %q: a segment ends with a dot", p)
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
				return fmt.Errorf("path %q: use A-Z, a-z, 0-9, . _ - and / only", p)
			}
		}
	}
	return nil
}

// checkSet applies the caps and path rules to a whole file set. It returns the file and the reason.
func checkSet(files []File) (file, reason string) {
	if len(files) > MaxFiles {
		return ".", fmt.Sprintf("%d files; at most %d", len(files), MaxFiles)
	}
	seen := map[string]string{}
	total := 0
	for _, f := range files {
		if err := ValidPath(f.Path); err != nil {
			return f.Path, err.Error()
		}
		if len(f.Data) > MaxFileBytes {
			return f.Path, fmt.Sprintf("%d bytes; at most %d", len(f.Data), MaxFileBytes)
		}
		total += len(f.Data)
		key := strings.ToLower(f.Path)
		if prev, dup := seen[key]; dup {
			return f.Path, "differs only by case from " + prev
		}
		seen[key] = f.Path
	}
	if total > MaxTotalBytes {
		return ".", fmt.Sprintf("%d bytes in total; at most %d", total, MaxTotalBytes)
	}
	return "", ""
}

// Parse reads agent.md from files: the front matter (D4) and the instructions after it. Its errors are
// *DefinitionError with no Name; the caller adds it.
func Parse(files []File) (Meta, string, error) {
	var data []byte
	found := false
	for _, f := range files {
		if f.Path == DefinitionFile {
			data, found = f.Data, true
			break
		}
	}
	if !found {
		return Meta{}, "", defErr("", DefinitionFile, "missing")
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return Meta{}, "", defErr("", DefinitionFile, "not UTF-8 text")
	}
	text := string(data)
	line, rest, ok := nextLine(text)
	if !ok || line != "---" {
		return Meta{}, "", defErr("", DefinitionFile, "starts with no --- line")
	}
	var m Meta
	seen := map[string]bool{}
	closed := false
	for rest != "" {
		line, rest, _ = nextLine(rest)
		if line == "---" {
			closed = true
			break
		}
		key, value, found := strings.Cut(line, ":")
		if !found {
			return Meta{}, "", defErr("", DefinitionFile, "front matter line %q is not key: value", line)
		}
		value = strings.TrimSpace(value)
		if seen[key] {
			return Meta{}, "", defErr("", DefinitionFile, "key %q appears twice", key)
		}
		seen[key] = true
		switch key {
		case "name":
			m.Name = value
		case "description":
			m.Description = value
		case "format":
			n, err := strconv.Atoi(value)
			if err != nil || strconv.Itoa(n) != value {
				return Meta{}, "", defErr("", DefinitionFile, "format %q is not a number", value)
			}
			m.Format = n
		default:
			return Meta{}, "", defErr("", DefinitionFile, "unknown key %q", key)
		}
	}
	if !closed {
		return Meta{}, "", defErr("", DefinitionFile, "front matter has no closing --- line")
	}
	for _, k := range []string{"name", "description", "format"} {
		if !seen[k] || (k == "name" && m.Name == "") || (k == "description" && m.Description == "") {
			return Meta{}, "", defErr("", DefinitionFile, "missing field %q", k)
		}
	}
	if m.Format != FormatVersion {
		return Meta{}, "", defErr("", DefinitionFile, "format %d is not supported; use %d", m.Format, FormatVersion)
	}
	if len(m.Description) > MaxDescriptionBytes {
		return Meta{}, "", defErr("", DefinitionFile, "description is %d bytes; at most %d", len(m.Description), MaxDescriptionBytes)
	}
	if strings.TrimSpace(rest) == "" {
		return Meta{}, "", defErr("", DefinitionFile, "no instructions after the front matter")
	}
	return m, rest, nil
}

// nextLine returns the first line without its LF or CRLF, and the text after it.
func nextLine(s string) (line, rest string, ok bool) {
	i := strings.IndexByte(s, '\n')
	if i < 0 {
		return strings.TrimSuffix(s, "\r"), "", s != ""
	}
	return strings.TrimSuffix(s[:i], "\r"), s[i+1:], true
}

// Verify checks a snapshot as the node must before it trusts one: name, paths, caps, front matter, and that
// the revision is the hash of the files.
func (s Snapshot) Verify() error {
	if err := ValidName(s.Name); err != nil {
		return defErr(s.Name, DefinitionFile, "%v", err)
	}
	if file, reason := checkSet(s.Files); file != "" {
		return defErr(s.Name, file, "%s", reason)
	}
	meta, _, err := Parse(s.Files)
	if err != nil {
		var de *DefinitionError
		if errors.As(err, &de) {
			de.Name = s.Name
		}
		return err
	}
	if meta.Name != s.Name {
		return defErr(s.Name, DefinitionFile, "name %q differs from the folder name %q", meta.Name, s.Name)
	}
	if got := Revision(s.Files); got != s.Revision {
		return defErr(s.Name, ".", "files hash to %s, not to the revision %q", got, s.Revision)
	}
	return nil
}

// Instructions returns the text after the front matter, or "" when the snapshot does not parse.
func (s Snapshot) Instructions() string {
	_, text, err := Parse(s.Files)
	if err != nil {
		return ""
	}
	return text
}

func sortedFiles(files []File) []File {
	out := append([]File(nil), files...)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
