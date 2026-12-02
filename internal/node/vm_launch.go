package node

import (
	"context"
	"os"

	"barelyworkingcode/operator/internal/container/runtimes"
)

// startVMLauncher runs the VM launcher (runtimes.ServeLaunches). A guest's node launches none.
func startVMLauncher(ctx context.Context, stateDir string) (func(), error) {
	if os.Getenv("OP_CONTAINER") == "1" {
		return func() {}, nil
	}
	return runtimes.ServeLaunches(ctx, stateDir)
}
