package base

import (
	"io"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/transport"
)

type Deps struct {
	Logger     telemetry.Logger
	Runtimes   container.Resolver
	StateDir   string // ~/.op
	Stdin      io.Reader
	Stdout     io.Writer // for a verb whose stdout is not a Result: node pipe
	LookupEnv  func(string) (string, bool)
	Transports transport.Factory
	Secrets    secret.Store
	NewNet     func(kind, loopDir string) (peernet.Network, error)
}
