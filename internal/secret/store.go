// Package secret keeps the owner's secrets behind one interface. The application reaches a secret
// only through Store, so the OS keystore can replace the file implementation without a rewrite.
package secret

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Store keeps named secret values.
type Store interface {
	// Get's error wraps ErrNotFound for a name that is not stored.
	Get(name string) (string, error)
	// Put creates the secret, or overwrites it and sets ReplacedAt.
	Put(name, value string) error
	// AddPath records a readable absolute path without storing its contents.
	AddPath(name, path string) error
	// Delete's error wraps ErrNotFound for a name that is not stored.
	Delete(name string) error
	// List gives names and dates, never values, sorted by name.
	List() ([]Info, error)
}

type Info struct {
	Name       string     `json:"name"`
	Path       string     `json:"path,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ReplacedAt *time.Time `json:"replaced_at"`
}

var (
	ErrNotFound = errors.New("no such secret")
	ErrExists   = errors.New("secret is already stored")
)

type PathReadError struct {
	Name, Path string
	Err        error
}

func (e *PathReadError) Error() string {
	return fmt.Sprintf("secret %s: cannot read %s: %v", e.Name, e.Path, e.Err)
}

func (e *PathReadError) Unwrap() error { return e.Err }

func (e *PathReadError) Hint() string {
	return "run: codex login, or op secret rm " + e.Name
}

type PathReplaceError struct{ Name string }

func (e *PathReplaceError) Error() string {
	return fmt.Sprintf("secret %s is a path; op secret rm %s, then add it again", e.Name, e.Name)
}

// Error is a store failure that carries the next step. Its text never holds a secret value.
type Error struct {
	Message string
	Hint    string
}

func (e *Error) Error() string { return e.Message }

var (
	namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
	envPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

// ValidName accepts a-z, 0-9 and -, up to 41 characters, starting with a letter or digit.
func ValidName(name string) error {
	if !namePattern.MatchString(name) {
		return errors.New("not a valid secret name: use a-z, 0-9 and -, start with a letter or digit, up to 41 characters")
	}
	return nil
}

// ValidEnvName accepts the name of an environment variable.
func ValidEnvName(name string) error {
	if !envPattern.MatchString(name) {
		return errors.New("not a valid environment variable name: use letters, digits and _, not starting with a digit")
	}
	return nil
}
