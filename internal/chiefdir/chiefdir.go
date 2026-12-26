// Package chiefdir records the chief of staff's folder, tool and configuration.
package chiefdir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type Kind int

const (
	// Failed is a filesystem or write refusal.
	Failed Kind = iota
	// Usage is a refused folder or flag value.
	Usage
)

type Error struct {
	Kind    Kind
	Message string
	Hint    string
}

func (e *Error) Error() string { return e.Message }

func failed(hint, format string, a ...any) *Error {
	return &Error{Kind: Failed, Message: fmt.Sprintf(format, a...), Hint: hint}
}

func usage(hint, format string, a ...any) *Error {
	return &Error{Kind: Usage, Message: fmt.Sprintf(format, a...), Hint: hint}
}

type Options struct {
	Dir      string // the folder; empty means the recorded one, else the default
	Home     string
	StateDir string
	Tool     string  // claude, codex, pi or agy; empty keeps the recorded tool, else claude
	Config   *string // a configuration of Tool; nil keeps the recorded one, "" clears it

	Assistant *string // the project that backs Voice Mode; nil keeps the recorded one, "" clears it
}

type Result struct {
	Dir    string `json:"dir"`
	Tool   string `json:"tool"`
	Config string `json:"config,omitempty"`
	Note   string `json:"note,omitempty"`

	AssistantProject string `json:"assistant_project,omitempty"`
}

// DefaultDir is the chief folder when none is given or recorded.
func DefaultDir(home string) string { return filepath.Join(home, "chief") }

// Init creates the chief folder if missing, writes nothing into it, and records it in chief.json.
func Init(o Options) (Result, error) {
	dir, err := resolveDir(o)
	if err != nil {
		return Result{}, err
	}
	tool, config, err := resolveTool(o.StateDir, o)
	if err != nil {
		return Result{}, err
	}
	assistant := AssistantProject(o.StateDir)
	if o.Assistant != nil {
		assistant = *o.Assistant
	}
	var existed bool
	if fi, err := os.Stat(dir); err == nil {
		if !fi.IsDir() {
			return Result{}, failed("pick another folder with --dir", "%s is not a folder", dir)
		}
		existed = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Result{}, failed("check the permissions of "+dir, "%v", err)
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return Result{}, failed("check the permissions of "+dir, "%v", err)
	}
	res := Result{Dir: dir, Tool: tool, Config: config, AssistantProject: assistant}
	if existed {
		es, err := os.ReadDir(dir)
		if err != nil {
			return Result{}, failed("check the permissions of "+dir, "%v", err)
		}
		if len(es) > 0 {
			res.Note = "folder already has files; left them alone"
		}
	}
	if err := saveRecord(o.StateDir, record{Dir: dir, Tool: tool, Config: config, AssistantProject: assistant}); err != nil {
		return res, failed("fix the cause and run: op chief set", "%v", err)
	}
	return res, nil
}

func resolveDir(o Options) (string, error) {
	label, dir := "--dir", o.Dir
	if dir == "" {
		rec, ok, err := Recorded(o.StateDir)
		if err != nil {
			return "", usage("fix ~/.op/chief.json", "%v", err)
		}
		if ok {
			label, dir = "the recorded folder", rec
		} else {
			label, dir = "the default folder", DefaultDir(o.Home)
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", failed("pass an absolute --dir", "cannot make %q absolute: %v", dir, err)
	}
	home, state := filepath.Clean(o.Home), filepath.Clean(o.StateDir)
	hint := "pick a folder under " + home + ", or link to it from there"
	if outside(home, abs) {
		return "", usage(hint, "%s %s is outside your home folder", label, abs)
	}
	if abs == home {
		return "", usage(hint, "%s %s is your home folder itself", label, abs)
	}
	if !outside(state, abs) {
		return "", usage(hint, "%s %s is the node's state folder or inside it", label, abs)
	}
	return abs, nil
}

// outside reports whether path is not base or a path under it. Neither side is resolved.
func outside(base, path string) bool {
	rel, err := filepath.Rel(base, path)
	return err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
