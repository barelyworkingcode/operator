package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

// RemoveBoot deletes the unit and its wants link. It stops nothing and leaves linger on. Changed is false when neither existed.
func RemoveBoot() (BootResult, error) {
	f, err := unitPaths()
	if err != nil {
		return BootResult{}, err
	}
	res := BootResult{Mechanism: "systemd-user", Path: f.unit}
	for _, p := range []string{f.link, f.unit} {
		err := os.Remove(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return res, bootFailed("make "+f.dir+" writable for "+f.user, "remove %s: %v", p, err)
		}
		res.Changed = true
	}
	return res, nil
}

// BootLoaded reports whether the wants link exists.
func BootLoaded(context.Context) (bool, error) {
	f, err := unitPaths()
	if err != nil {
		return false, err
	}
	_, err = os.Lstat(f.link)
	return err == nil, nil
}

// StopBoot stops nothing on Linux: the unit has no manager call here.
func StopBoot(context.Context) (bool, error) { return false, nil }

// LaunchBoot starts a detached node from e.Self; it returns when the node is ready.
func LaunchBoot(ctx context.Context, e BootEntry) error {
	if _, _, err := Ensure(ctx, e.StateDir, e.Self); err != nil {
		return bootFailed("read "+filepath.Join(dirPath(e.StateDir), errLogFile), "start the node %s: %v", e.Self, err)
	}
	return nil
}
