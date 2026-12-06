package hosts

import (
	"fmt"
	"os"
	"path/filepath"
)

// LockFile is the exclusive lock file serializing read-modify-write updates to hosts.json.
const LockFile = "hosts.lock"

// WithLock runs fn while holding the exclusive hosts.lock for stateDir.
func WithLock(stateDir string, fn func() error) error {
	if err := os.MkdirAll(stateDir, dirMode); err != nil {
		return fmt.Errorf("create %s: %w", stateDir, err)
	}
	path := filepath.Join(stateDir, LockFile)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, fileMode)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	if err := lockFd(f); err != nil {
		return fmt.Errorf("lock %s: %w", path, err)
	}
	return fn()
}
