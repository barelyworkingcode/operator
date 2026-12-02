package node

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

func launchTarget() string { return "gui/" + strconv.Itoa(os.Getuid()) + "/" + launchLabel }

// InstallBoot writes the LaunchAgent. It calls no launchctl: LaunchBoot loads it, and an ssh host's node runs now while launchd loads the file at the next login.
func InstallBoot(e BootEntry) (BootResult, error) {
	path, err := plistPath()
	if err != nil {
		return BootResult{}, err
	}
	changed, err := writeIfChanged(path, plistText(e), 0o644)
	if err != nil {
		return BootResult{}, bootFailed("make "+filepath.Dir(path)+" writable for this account", "%v", err)
	}
	return BootResult{Mechanism: "launchagent", Path: path, Changed: changed}, nil
}

// RemoveBoot deletes the LaunchAgent file. Changed is false when there was none.
func RemoveBoot() (BootResult, error) {
	path, err := plistPath()
	if err != nil {
		return BootResult{}, err
	}
	res := BootResult{Mechanism: "launchagent", Path: path}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return res, nil
		}
		return res, bootFailed("make "+filepath.Dir(path)+" writable for this account", "remove %s: %v", path, err)
	}
	res.Changed = true
	return res, nil
}

// BootLoaded reports whether launchd has the job. A launchctl that ran and answered non-zero means it has not.
func BootLoaded(ctx context.Context) (bool, error) {
	err := runService(ctx, "launchctl", "print", launchTarget())
	if err == nil {
		return true, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return false, nil
	}
	return false, bootFailed("check that launchctl runs for this account", "check %s: launchctl print: %v", launchLabel, err)
}

// StopBoot unloads the job when it is loaded; launchd ends its process first.
func StopBoot(ctx context.Context) (bool, error) {
	loaded, err := BootLoaded(ctx)
	if err != nil || !loaded {
		return false, err
	}
	if err := runService(ctx, "launchctl", "bootout", launchTarget()); err != nil {
		return false, bootFailed("run: launchctl bootout "+launchTarget(), "unload %s: launchctl bootout: %v", launchLabel, err)
	}
	return true, nil
}

// LaunchBoot loads the job, which starts the node (RunAtLoad). A job that is loaded already is unloaded first.
func LaunchBoot(ctx context.Context, e BootEntry) error {
	path, err := plistPath()
	if err != nil {
		return err
	}
	if _, err := StopBoot(ctx); err != nil {
		return err
	}
	if err := os.MkdirAll(dirPath(e.StateDir), dirMode); err != nil {
		return bootFailed("make "+e.StateDir+" writable for this account", "create %s: %v", dirPath(e.StateDir), err)
	}
	if err := runService(ctx, "launchctl", "bootstrap", "gui/"+strconv.Itoa(os.Getuid()), path); err != nil {
		return bootFailed("read "+filepath.Join(dirPath(e.StateDir), errLogFile)+"; run: launchctl print "+launchTarget(),
			"load %s: launchctl bootstrap: %v", path, err)
	}
	return nil
}
