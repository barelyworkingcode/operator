package project

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

const (
	DefaultEnvCPUs      = 4
	DefaultEnvMemory    = "2g"
	DefaultEnvBaseLinux = "debian:trixie-slim"
	DefaultEnvBaseMacOS = "op-macos-base"
)

var (
	envMemoryRe   = regexp.MustCompile(`^[0-9]+[kKmMgGtT]?$`)
	envToolNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/-]*$`)
)

type EnvBase struct {
	Linux string `json:"linux,omitempty"`
	MacOS string `json:"macos,omitempty"`
}

type EnvSetup struct {
	Linux []string `json:"linux,omitempty"`
	MacOS []string `json:"macos,omitempty"`
}

type Env struct {
	CPUs   int               `json:"cpus,omitempty"`
	Memory string            `json:"memory,omitempty"`
	Base   EnvBase           `json:"base,omitempty"`
	Tools  map[string]string `json:"tools,omitempty"`
	Setup  EnvSetup          `json:"setup,omitempty"`
}

// DefaultEnv returns the default worker environment specification.
func DefaultEnv() Env {
	return Env{
		CPUs:   DefaultEnvCPUs,
		Memory: DefaultEnvMemory,
		Base: EnvBase{
			Linux: DefaultEnvBaseLinux,
			MacOS: DefaultEnvBaseMacOS,
		},
	}
}

// WithDefaults fills omitted CPUs, Memory, and Base fields from DefaultEnv.
func (e Env) WithDefaults() Env {
	d := DefaultEnv()
	if e.CPUs == 0 {
		e.CPUs = d.CPUs
	}
	if e.Memory == "" {
		e.Memory = d.Memory
	}
	if e.Base.Linux == "" {
		e.Base.Linux = d.Base.Linux
	}
	if e.Base.MacOS == "" {
		e.Base.MacOS = d.Base.MacOS
	}
	return e
}

// Hash returns the 12-char lowercase hex SHA-256 of canonical JSON of {base, tools, setup}.
// CPUs and Memory are excluded because they do not affect the built image.
func (e Env) Hash() string {
	d := e.WithDefaults()
	type hashInput struct {
		Base  EnvBase           `json:"base"`
		Tools map[string]string `json:"tools,omitempty"`
		Setup EnvSetup          `json:"setup"`
	}
	b, _ := json.Marshal(hashInput{
		Base:  d.Base,
		Tools: e.Tools,
		Setup: e.Setup,
	})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:12]
}

// ImageHash folds the SHA-256 of the op binary baked into the image into the env hash, so a host
// upgrade changes the cache key even when the env does not.
func (e Env) ImageHash(opSHA256 string) string {
	sum := sha256.Sum256([]byte(e.Hash() + ":" + opSHA256))
	return hex.EncodeToString(sum[:])[:12]
}

// Validate checks e's fields at the boundary.
func (e Env) Validate() error {
	if e.CPUs < 0 {
		return fmt.Errorf("%w: env cpus must not be negative", ErrInvalid)
	}
	if e.Memory != "" && !envMemoryRe.MatchString(e.Memory) {
		return fmt.Errorf("%w: env memory %q must look like 4g or 512m", ErrInvalid, e.Memory)
	}
	if e.Base.Linux != "" && (strings.ContainsFunc(e.Base.Linux, isUnsafeRefChar) || strings.HasPrefix(e.Base.Linux, "-")) {
		return fmt.Errorf("%w: env base.linux %q is not a valid image reference", ErrInvalid, e.Base.Linux)
	}
	if e.Base.MacOS != "" && (strings.ContainsFunc(e.Base.MacOS, isUnsafeRefChar) || strings.HasPrefix(e.Base.MacOS, "-")) {
		return fmt.Errorf("%w: env base.macos %q is not a valid VM image name", ErrInvalid, e.Base.MacOS)
	}
	for k, v := range e.Tools {
		if !envToolNameRe.MatchString(k) {
			return fmt.Errorf("%w: env tool name %q is not valid", ErrInvalid, k)
		}
		if v == "" || strings.ContainsFunc(v, isUnsafeRefChar) {
			return fmt.Errorf("%w: env tool %q version %q is not valid", ErrInvalid, k, v)
		}
	}
	for _, cmd := range e.Setup.Linux {
		if cmd == "" || strings.ContainsRune(cmd, 0) || strings.ContainsAny(cmd, "\r\n") {
			return fmt.Errorf("%w: env setup.linux command must be a non-empty single line without NUL", ErrInvalid)
		}
	}
	for _, cmd := range e.Setup.MacOS {
		if cmd == "" || strings.ContainsRune(cmd, 0) || strings.ContainsAny(cmd, "\r\n") {
			return fmt.Errorf("%w: env setup.macos command must be a non-empty single line without NUL", ErrInvalid)
		}
	}
	return nil
}

func isUnsafeRefChar(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) || r == '"' || r == '\'' || r == '\\'
}
