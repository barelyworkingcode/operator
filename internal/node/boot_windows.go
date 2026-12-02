package node

import (
	"context"

	"barelyworkingcode/operator/internal/protocol"
)

// On Windows scripts/node-setup.ps1 registers the scheduled task; Go sets no boot entry.
func unsupportedBoot() *protocol.Error {
	return bootFailed("on Windows, run scripts/node-setup.ps1, which sets the scheduled task "+bootName, "node install is not supported on windows")
}

func InstallBoot(BootEntry) (BootResult, error)   { return BootResult{}, unsupportedBoot() }
func RemoveBoot() (BootResult, error)             { return BootResult{}, unsupportedBoot() }
func BootLoaded(context.Context) (bool, error)    { return false, unsupportedBoot() }
func StopBoot(context.Context) (bool, error)      { return false, unsupportedBoot() }
func LaunchBoot(context.Context, BootEntry) error { return unsupportedBoot() }
