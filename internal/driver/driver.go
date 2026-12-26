// Package driver stores external container/VM driver scripts on the chief and
// materializes content-hashed copies on pinned nodes.
package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/chiefpin"
)

const (
	Prefix       = "driver:"
	MaxFileBytes = 256 * 1024 // fits inside 1 MiB config.pull frame
)

var validNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ValidName checks that name is a lowercase driver identifier (1-32 chars, a-z, 0-9, -).
func ValidName(name string) error {
	if !validNameRe.MatchString(name) {
		return fmt.Errorf("invalid driver name %q: must match ^[a-z0-9][a-z0-9-]{0,31}$", name)
	}
	return nil
}

// ParseEngine extracts the driver name from an engine string like "driver:tart".
func ParseEngine(engine string) (string, bool) {
	name, ok := strings.CutPrefix(engine, Prefix)
	if !ok || ValidName(name) != nil {
		return "", false
	}
	return name, true
}

// Dir is the chief's driver script directory (<stateDir>/drivers).
func Dir(stateDir string) string {
	return filepath.Join(stateDir, "drivers")
}

// CacheDir is the node's content-hashed driver cache (<stateDir>/cache/drivers).
func CacheDir(stateDir string) string {
	return filepath.Join(stateDir, "cache", "drivers")
}

// Store reads driver scripts from <stateDir>/drivers.
type Store struct {
	stateDir string
}

// Open returns a Store rooted at stateDir.
func Open(stateDir string) *Store {
	return &Store{stateDir: stateDir}
}

// Read loads <stateDir>/drivers/<name>, refusing symlinks, non-regular files, and files over MaxFileBytes.
func (s *Store) Read(name string) (body []byte, sha256Hex string, err error) {
	if err := ValidName(name); err != nil {
		return nil, "", err
	}
	path := filepath.Join(Dir(s.stateDir), name)
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, "", fmt.Errorf("driver %s: %w", name, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, "", fmt.Errorf("driver %s: symlinks are not allowed", name)
	}
	if !fi.Mode().IsRegular() {
		return nil, "", fmt.Errorf("driver %s: not a regular file", name)
	}
	if fi.Size() > MaxFileBytes {
		return nil, "", fmt.Errorf("driver %s: file size %d exceeds limit %d bytes", name, fi.Size(), MaxFileBytes)
	}
	body, err = os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("driver %s: %w", name, err)
	}
	if len(body) > MaxFileBytes {
		return nil, "", fmt.Errorf("driver %s: file size %d exceeds limit %d bytes", name, len(body), MaxFileBytes)
	}
	sum := sha256.Sum256(body)
	return body, hex.EncodeToString(sum[:]), nil
}

// Materialize atomically writes each driver to <stateDir>/cache/drivers/<name>-<sha16> (mode 0700)
// and prunes stale regular files in CacheDir without touching subdirectories.
func Materialize(stateDir string, drivers []chiefpin.Driver) error {
	dir := CacheDir(stateDir)
	if len(drivers) > 0 {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create driver cache %s: %w", dir, err)
		}
	}
	keep := make(map[string]bool, len(drivers))
	for _, d := range drivers {
		if err := ValidName(d.Name); err != nil {
			return err
		}
		if len(d.SHA256) != 64 {
			return fmt.Errorf("driver %s: invalid sha256 %q", d.Name, d.SHA256)
		}
		if len(d.Body) > MaxFileBytes {
			return fmt.Errorf("driver %s: size %d exceeds limit %d bytes", d.Name, len(d.Body), MaxFileBytes)
		}
		sum := sha256.Sum256(d.Body)
		if got := hex.EncodeToString(sum[:]); got != d.SHA256 {
			return fmt.Errorf("driver %s: bundle sha256 mismatch (got %s, want %s)", d.Name, got, d.SHA256)
		}
		base := d.Name + "-" + d.SHA256[:16]
		keep[base] = true
		target := filepath.Join(dir, base)
		if sameCachedFile(target, d.SHA256) {
			continue
		}
		if err := atomicfile.Write(target, d.Body, 0o700); err != nil {
			return fmt.Errorf("materialize driver %s: %w", d.Name, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read driver cache %s: %w", dir, err)
	}
	for _, e := range entries {
		// Leave subdirectories (e.g. driver-owned metadata/logs) untouched.
		if e.IsDir() || keep[e.Name()] {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
	return nil
}

// ResolveCached returns the path to a materialized driver script after verifying its SHA-256 on disk.
func ResolveCached(stateDir, name, wantSHA string) (string, error) {
	if err := ValidName(name); err != nil {
		return "", err
	}
	if len(wantSHA) != 64 {
		return "", fmt.Errorf("driver %s: invalid sha256 %q", name, wantSHA)
	}
	path := filepath.Join(CacheDir(stateDir), name+"-"+wantSHA[:16])
	fi, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("driver %s cache: %w", name, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("driver %s cache: not a regular file", name)
	}
	if fi.Size() > MaxFileBytes {
		return "", fmt.Errorf("driver %s cache: size %d exceeds limit %d bytes", name, fi.Size(), MaxFileBytes)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("driver %s cache: %w", name, err)
	}
	sum := sha256.Sum256(body)
	if got := hex.EncodeToString(sum[:]); got != wantSHA {
		return "", fmt.Errorf("driver %s cache: sha256 mismatch (got %s, want %s)", name, got, wantSHA)
	}
	return path, nil
}

func sameCachedFile(path, wantSHA string) bool {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o700 {
		return false
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]) == wantSHA
}
