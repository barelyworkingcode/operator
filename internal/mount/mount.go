package mount

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Mount struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Mode   string `json:"mode"` // "ro" | "rw"
}

// Parse reads <host>:<container>:ro|rw. The mode is required. The split runs
// from the right so a host path may hold a colon.
func Parse(s string) (Mount, error) {
	rest, mode, ok := cutLast(s, ":")
	if !ok {
		return Mount{}, fmt.Errorf("mount %q: want <host>:<container>:ro|rw", s)
	}
	src, target, ok := cutLast(rest, ":")
	if !ok {
		return Mount{}, fmt.Errorf("mount %q: want <host>:<container>:ro|rw", s)
	}
	if mode != "ro" && mode != "rw" {
		return Mount{}, fmt.Errorf("mount %q: mode must be ro or rw, got %q", s, mode)
	}
	if src == "~" || strings.HasPrefix(src, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return Mount{}, fmt.Errorf("mount %q: find home folder: %w", s, err)
		}
		src = filepath.Join(home, src[1:])
	}
	m := Mount{Source: src, Target: target, Mode: mode}
	if err := m.Validate(); err != nil {
		return Mount{}, fmt.Errorf("mount %q: %w", s, err)
	}
	return m, nil
}

func (m Mount) Validate() error {
	if !filepath.IsAbs(m.Source) {
		return fmt.Errorf("host path %q must be absolute", m.Source)
	}
	if !strings.HasPrefix(m.Target, "/") {
		return fmt.Errorf("container path %q must be absolute", m.Target)
	}
	if m.Mode != "ro" && m.Mode != "rw" {
		return fmt.Errorf("mode must be ro or rw, got %q", m.Mode)
	}
	return nil
}

func cutLast(s, sep string) (before, after string, ok bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}
