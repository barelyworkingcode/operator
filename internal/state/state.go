package state

import (
	"fmt"
	"os"
	"path/filepath"
)

const dirMode = 0o700

func Dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home folder: %w", err)
	}
	return filepath.Join(home, ".op"), nil
}

func EnsureLog() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	logDir := filepath.Join(dir, "log")
	if err := os.MkdirAll(logDir, dirMode); err != nil {
		return "", fmt.Errorf("create %s: %w", logDir, err)
	}
	return filepath.Join(logDir, "op.jsonl"), nil
}
