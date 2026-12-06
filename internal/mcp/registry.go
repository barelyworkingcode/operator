// Package mcp keeps a node's registry of MCP servers and supervises their connections.
package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/secret"
)

const FileName = "mcp.json"

var (
	ErrNotFound = errors.New("the name is unknown")
	ErrExists   = errors.New("mcp already registered")
	ErrInvalid  = errors.New("invalid mcp")
)

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
var headerPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,127}$`)

type Entry struct {
	Name         string    `json:"name"`
	Command      []string  `json:"command,omitempty"`
	URL          string    `json:"url,omitempty"`
	Secret       string    `json:"secret,omitempty"` // secret name
	SecretHeader string    `json:"secret_header,omitempty"`
	Node         string    `json:"node,omitempty"` // the node that runs it; empty is the chief itself
	AddedAt      time.Time `json:"added_at"`
}

type File struct {
	MCPs []Entry `json:"mcps"`
}

func path(stateDir string) string { return filepath.Join(stateDir, FileName) }

// Load reads the registry; a missing file is an empty one and unknown fields are ignored.
func Load(stateDir string) (File, error) {
	data, err := os.ReadFile(path(stateDir))
	if errors.Is(err, fs.ErrNotExist) {
		return File{MCPs: []Entry{}}, nil
	}
	if err != nil {
		return File{}, fmt.Errorf("read %s: %w", path(stateDir), err)
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, fmt.Errorf("%s: %w", path(stateDir), err)
	}
	if f.MCPs == nil {
		f.MCPs = []Entry{}
	}
	return f, nil
}

func ValidName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("%w: a name uses a-z, 0-9 and -, starts with a letter or digit, up to 41 characters", ErrInvalid)
	}
	return nil
}

func Validate(e Entry) error {
	if err := ValidName(e.Name); err != nil {
		return err
	}
	if e.Node != "" {
		if len(e.Node) > 253 || strings.ContainsAny(e.Node, " \t\r\n/:") {
			return fmt.Errorf("%w: --node takes a node name", ErrInvalid)
		}
		if e.Secret != "" {
			return fmt.Errorf("%w: a secret-bound HTTP MCP runs on the chief, so its secret stays there; omit --node", ErrInvalid)
		}
	}
	if (len(e.Command) > 0) == (e.URL != "") {
		return fmt.Errorf("%w: give exactly one of a command or --url", ErrInvalid)
	}
	if e.URL != "" {
		if err := ValidURL(e.URL); err != nil {
			return err
		}
		if e.Secret != "" {
			if err := secret.ValidName(e.Secret); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalid, err)
			}
		}
		if e.SecretHeader != "" {
			if e.Secret == "" {
				return fmt.Errorf("%w: a secret header requires a secret name", ErrInvalid)
			}
			return ValidHeaderName(e.SecretHeader)
		}
		return nil
	}
	if e.Secret != "" || e.SecretHeader != "" {
		return fmt.Errorf("%w: --secret requires --url", ErrInvalid)
	}
	if strings.TrimSpace(e.Command[0]) == "" {
		return fmt.Errorf("%w: the command is empty", ErrInvalid)
	}
	for _, a := range e.Command {
		if strings.ContainsRune(a, 0) {
			return fmt.Errorf("%w: the command holds a NUL byte", ErrInvalid)
		}
	}
	return nil
}

func ValidURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.IndexFunc(raw, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	}) >= 0 {
		return fmt.Errorf("%w: give an HTTP MCP URL with a host, without userinfo or control characters", ErrInvalid)
	}
	host := u.Hostname()
	ip, _ := netip.ParseAddr(host)
	if u.Scheme == "https" || (u.Scheme == "http" && (strings.EqualFold(host, "localhost") || ip.IsLoopback())) {
		return nil
	}
	return fmt.Errorf("%w: an HTTP MCP URL requires HTTPS or loopback HTTP", ErrInvalid)
}

func ValidHeaderName(name string) error {
	if !headerPattern.MatchString(name) {
		return fmt.Errorf("%w: invalid HTTP secret header name", ErrInvalid)
	}
	switch strings.ToLower(name) {
	case "host", "content-length", "transfer-encoding", "content-type", "accept", "mcp-session-id", "mcp-protocol-version":
		return fmt.Errorf("%w: HTTP secret header is managed by the transport", ErrInvalid)
	}
	return nil
}

// Put adds a new entry; a name already held is ErrExists.
func Put(stateDir string, e Entry) (Entry, error) {
	if err := Validate(e); err != nil {
		return Entry{}, err
	}
	f, err := Load(stateDir)
	if err != nil {
		return Entry{}, err
	}
	for _, have := range f.MCPs {
		if have.Name == e.Name {
			return Entry{}, fmt.Errorf("mcp %q: %w", e.Name, ErrExists)
		}
	}
	e.AddedAt = time.Now().UTC().Truncate(time.Second)
	f.MCPs = append(f.MCPs, e)
	return e, atomicfile.WriteJSON(path(stateDir), f, 0o600)
}

func Remove(stateDir, name string) error {
	f, err := Load(stateDir)
	if err != nil {
		return err
	}
	before := len(f.MCPs)
	f.MCPs = slices.DeleteFunc(f.MCPs, func(e Entry) bool { return e.Name == name })
	if len(f.MCPs) == before {
		return fmt.Errorf("mcp %q: %w", name, ErrNotFound)
	}
	return atomicfile.WriteJSON(path(stateDir), f, 0o600)
}
