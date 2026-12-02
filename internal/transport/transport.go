package transport

import (
	"context"
	"errors"
	"io"
)

var ErrNoOp = errors.New("the host has no op installed")

// Platform words are GOOS and GOARCH.
type Platform struct{ OS, Arch string }

type Installed struct {
	Path    string
	Changed bool
}

type Transport interface {
	Kind() string // "local" | "container-exec"
	// Platform works with no op on the host.
	Platform(ctx context.Context) (Platform, error)
	Install(ctx context.Context, bin io.Reader, sha256Hex string) (Installed, error)
	// Dial runs `op node pipe` on the host. Dial, or the first read, returns an
	// error that wraps ErrNoOp when the host has no op. Close ends it and waits for its exit.
	Dial(ctx context.Context) (io.ReadWriteCloser, error)
}
