// Package service is the registry of the commands a node offers as named services (docs/DESIGN.md section 23).
package service

import (
	"fmt"
	"path/filepath"
	"regexp"
	"time"
	"unicode"

	"barelyworkingcode/operator/internal/hosts"
)

const (
	SchemaV1     = 1
	LifecycleJob = "per-job"
	ModeJob      = "job"
	// RoleService is the hello role of a node that holds at least one service.
	RoleService = "service"

	MaxMediaTypes = 8
	MaxNote       = 200
)

// Limit ranges and defaults. MaxMediaS 0 means unset.
const (
	MaxBytesCap       = 268435456
	DefaultMaxBytes   = 33554432
	MaxMediaSCap      = 86400
	TimeoutCap        = 3600
	DefaultTimeoutS   = 300
	ConcurrencyCap    = 4
	DefaultConcurrent = 1
)

var (
	interfaceRule = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}/[1-9][0-9]{0,2}$`)
	mediaRule     = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]*/[a-z0-9][a-z0-9.+_-]*$`)
)

// InterfaceRule is the rule an interface name follows, for a message.
const InterfaceRule = "a lowercase name, a slash and a version, such as stt/1"

type Limits struct {
	MaxInputBytes  int64 `json:"max_input_bytes"`
	MaxOutputBytes int64 `json:"max_output_bytes"`
	MaxMediaS      int   `json:"max_media_s"`
	TimeoutS       int   `json:"timeout_s"`
	Concurrency    int   `json:"concurrency"`
}

// Descriptor is what a caller may see of a service. It never holds the command.
type Descriptor struct {
	Interface string   `json:"interface"`
	Schema    int      `json:"schema"`
	In        []string `json:"in"`
	Out       []string `json:"out"`
	Note      string   `json:"note"`
	External  bool     `json:"external"`
	Lifecycle string   `json:"lifecycle"`
	Mode      string   `json:"mode"`
	Limits    Limits   `json:"limits"`
}

// Entry is a descriptor plus what only the node's own file holds.
type Entry struct {
	Descriptor
	Cmd     []string  `json:"cmd"`
	AddedAt time.Time `json:"added_at"`
}

// Supported reports whether this build runs the entry: a reader that meets another lifecycle or mode leaves it out.
func (e Entry) Supported() bool {
	return e.Lifecycle == LifecycleJob && e.Mode == ModeJob
}

// Public drops the command and the time: the only form that leaves the node.
func (e Entry) Public() Descriptor {
	d := e.Descriptor
	d.In = append([]string{}, d.In...)
	d.Out = append([]string{}, d.Out...)
	return d
}

// WithDefaults fills what the owner left out. Zero MaxMediaS stays zero: it means unset.
func (e Entry) WithDefaults() Entry {
	if e.Schema == 0 {
		e.Schema = SchemaV1
	}
	if e.Lifecycle == "" {
		e.Lifecycle = LifecycleJob
	}
	if e.Mode == "" {
		e.Mode = ModeJob
	}
	l := &e.Limits
	if l.MaxInputBytes == 0 {
		l.MaxInputBytes = DefaultMaxBytes
	}
	if l.MaxOutputBytes == 0 {
		l.MaxOutputBytes = DefaultMaxBytes
	}
	if l.TimeoutS == 0 {
		l.TimeoutS = DefaultTimeoutS
	}
	if l.Concurrency == 0 {
		l.Concurrency = DefaultConcurrent
	}
	return e
}

// Validate checks every rule of the descriptor and that cmd[0] is an absolute path. It does not
// touch the disk: the CLI checks that the file exists and runs.
func (e Entry) Validate() error {
	if !interfaceRule.MatchString(e.Interface) {
		return fmt.Errorf("interface %q must be %s", e.Interface, InterfaceRule)
	}
	if e.Schema != SchemaV1 {
		return fmt.Errorf("schema %d is not supported", e.Schema)
	}
	for name, list := range map[string][]string{"in": e.In, "out": e.Out} {
		if len(list) < 1 || len(list) > MaxMediaTypes {
			return fmt.Errorf("%s needs 1 to %d media types, not %d", name, MaxMediaTypes, len(list))
		}
		for _, m := range list {
			if !mediaRule.MatchString(m) {
				return fmt.Errorf("media type %q in %s must be lowercase type/subtype with no parameters", m, name)
			}
		}
	}
	if len([]rune(e.Note)) > MaxNote {
		return fmt.Errorf("note is longer than %d characters", MaxNote)
	}
	for _, r := range e.Note {
		if unicode.IsControl(r) {
			return fmt.Errorf("note holds a control character")
		}
	}
	if e.Lifecycle != LifecycleJob {
		return fmt.Errorf("lifecycle %q is not supported; use %s", e.Lifecycle, LifecycleJob)
	}
	if e.Mode != ModeJob {
		return fmt.Errorf("mode %q is not supported; use %s", e.Mode, ModeJob)
	}
	l := e.Limits
	switch {
	case l.MaxInputBytes < 1 || l.MaxInputBytes > MaxBytesCap:
		return fmt.Errorf("max input must be 1 byte to %d MiB", MaxBytesCap>>20)
	case l.MaxOutputBytes < 1 || l.MaxOutputBytes > MaxBytesCap:
		return fmt.Errorf("max output must be 1 byte to %d MiB", MaxBytesCap>>20)
	case l.MaxMediaS < 0 || l.MaxMediaS > MaxMediaSCap:
		return fmt.Errorf("max media must be 0 to %d seconds", MaxMediaSCap)
	case l.TimeoutS < 1 || l.TimeoutS > TimeoutCap:
		return fmt.Errorf("timeout must be 1 to %d seconds", TimeoutCap)
	case l.Concurrency < 1 || l.Concurrency > ConcurrencyCap:
		return fmt.Errorf("concurrency must be 1 to %d", ConcurrencyCap)
	}
	if len(e.Cmd) == 0 || !filepath.IsAbs(e.Cmd[0]) && !hosts.IsWindowsAbs(e.Cmd[0]) {
		return fmt.Errorf("cmd must start with an absolute path")
	}
	return nil
}
