// Package projecthost holds what a project that runs in a container needs from the machine
// that holds the project.
package projecthost

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DirError is a project folder CheckDir refuses. Missing is true when the folder is not there.
type DirError struct {
	Dir     string
	Rule    string
	Missing bool
}

func (e *DirError) Error() string { return fmt.Sprintf("project folder %s: %s", e.Dir, e.Rule) }

// CheckDir resolves dir through its symlinks and refuses a folder a container must not mount: one
// that is not a directory, a root, the home folder or any parent of it, the state folder or any
// parent of it, or anything inside the state folder. The resolved path is what the container mounts,
// so a symlink to a refused folder is refused too. An error names the folder and the rule only.
func CheckDir(home, stateDir, dir string) (resolved string, err error) {
	resolved, err = filepath.EvalSymlinks(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", &DirError{Dir: dir, Rule: "the folder does not exist", Missing: true}
		}
		return "", &DirError{Dir: dir, Rule: "the folder cannot be resolved"}
	}
	if resolved, err = filepath.Abs(resolved); err != nil {
		return "", &DirError{Dir: dir, Rule: "the folder cannot be resolved"}
	}
	fi, err := os.Stat(resolved)
	if err != nil {
		return "", &DirError{Dir: dir, Rule: "the folder cannot be read", Missing: errors.Is(err, os.ErrNotExist)}
	}
	if !fi.IsDir() {
		return "", &DirError{Dir: dir, Rule: "it is not a folder"}
	}
	if resolved == filepath.VolumeName(resolved)+string(filepath.Separator) {
		return "", &DirError{Dir: dir, Rule: "a root folder is never mounted"}
	}
	home, state := resolve(home), resolve(stateDir)
	switch {
	case within(resolved, home) && within(home, resolved):
		return "", &DirError{Dir: dir, Rule: "the home folder is never mounted"}
	case within(home, resolved):
		return "", &DirError{Dir: dir, Rule: "a parent of the home folder is never mounted"}
	case within(state, resolved) && within(resolved, state):
		return "", &DirError{Dir: dir, Rule: "the state folder is never mounted"}
	case within(state, resolved):
		return "", &DirError{Dir: dir, Rule: "a parent of the state folder is never mounted"}
	case within(resolved, state):
		return "", &DirError{Dir: dir, Rule: "a folder inside the state folder is never mounted"}
	}
	return resolved, nil
}

// resolve is p with its symlinks resolved, or p cleaned when it cannot be.
func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	if a, err := filepath.Abs(p); err == nil {
		p = a
	}
	return filepath.Clean(p)
}

// within reports whether child is parent or inside it.
func within(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
