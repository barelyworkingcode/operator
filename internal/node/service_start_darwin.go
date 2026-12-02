package node

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

const (
	serviceStartWait  = 30 * time.Second // same bound as node install's awaitNodeExe
	serviceStartRetry = 100 * time.Millisecond
)

// startByService starts the node through the loaded LaunchAgent. handled is false, and no service
// tool has run, unless the service file exists and names this state folder as its WorkingDirectory.
func startByService(ctx context.Context, stateDir string) (Info, bool, error) {
	path, err := plistPath()
	if err != nil {
		return Info{}, false, nil
	}
	if dir, ok := plistWorkingDir(path); !ok || dir != stateDir {
		return Info{}, false, nil
	}
	loaded, err := BootLoaded(ctx)
	if err != nil {
		return Info{}, true, serviceStartError(stateDir, err)
	}
	if !loaded {
		return Info{}, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, serviceStartWait)
	defer cancel()
	// An old node that is still exiting holds node.lock; kickstart does nothing while its job runs.
	// A node that launchd is booting holds it too, and answers soon: leave it to Ensure's old path.
	for {
		held, err := lockFile(ctx, filepath.Join(dirPath(stateDir), nodeLockFile), false)
		if err == nil {
			held.Close()
			break
		}
		if !errors.Is(err, errLocked) {
			return Info{}, true, serviceStartError(stateDir, fmt.Errorf("wait for the old node to exit: %w", err))
		}
		if _, ok := running(ctx, stateDir); ok {
			return Info{}, false, nil
		}
		select {
		case <-ctx.Done():
			return Info{}, true, serviceStartError(stateDir, fmt.Errorf("wait for the old node to exit: %w", ctx.Err()))
		case <-time.After(serviceStartRetry):
		}
	}
	if err := runService(ctx, "launchctl", "kickstart", launchTarget()); err != nil {
		return Info{}, true, serviceStartError(stateDir, fmt.Errorf("launchctl kickstart: %w", err))
	}
	tick := time.NewTicker(serviceStartRetry)
	defer tick.Stop()
	for {
		if info, ok := running(ctx, stateDir); ok {
			return info, true, nil
		}
		select {
		case <-ctx.Done():
			return Info{}, true, serviceStartError(stateDir, fmt.Errorf("no answer within %s", serviceStartWait))
		case <-tick.C:
		}
	}
}

func serviceStartError(stateDir string, cause error) error {
	return &StartError{
		Message: fmt.Sprintf("start the node through launchd (%s): %v", launchLabel, cause),
		Hint:    fmt.Sprintf("read %s; run: launchctl print %s", filepath.Join(dirPath(stateDir), errLogFile), launchTarget()),
	}
}
