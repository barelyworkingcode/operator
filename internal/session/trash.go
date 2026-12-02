package session

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// trashKeep is how long a killed session's folder stays before the trash job removes it.
const trashKeep = 14 * 24 * time.Hour

// trashStamp is the kill time trashDestination writes into a folder name, with its optional -<n>.
var trashStamp = regexp.MustCompile(`-(\d{8}T\d{6}Z)(?:-\d+)?$`)

// EmptyTrash removes the session folders killed more than trashKeep before now. Before any goes it raises
// the event counter floor to their highest event number, so a number is never issued twice.
func (m *Manager) EmptyTrash(ctx context.Context, now time.Time) error {
	old, err := m.expiredTrash(now)
	if err != nil {
		return err
	}
	var failed []string
	for _, dir := range old {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := os.RemoveAll(dir); err != nil {
			failed = append(failed, fmt.Sprintf("cannot remove %s: %v", dir, err))
		}
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

// expiredTrash lists the folders due for removal and records their highest event number in the floor.
func (m *Manager) expiredTrash(now time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	owned := map[string]bool{}
	for _, r := range m.records {
		if t := r.Trash(); t != "" {
			owned[t] = true
		}
	}
	var old []string
	for _, root := range []string{filepath.Join(filepath.Dir(m.root), trashDir), filepath.Join(m.root, ".trash")} {
		dirs, err := os.ReadDir(root)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", root, err)
		}
		for _, d := range dirs {
			dir := filepath.Join(root, d.Name())
			if !d.IsDir() || owned[dir] {
				continue
			}
			sub := trashStamp.FindStringSubmatch(d.Name())
			if sub == nil {
				continue
			}
			at, err := time.Parse(trashTimeFormat, sub[1])
			if err != nil || now.Sub(at) < trashKeep {
				continue
			}
			old = append(old, dir)
		}
	}
	highest := 0
	for _, dir := range old {
		n, err := lastSeq(filepath.Join(dir, eventsFile))
		if err != nil {
			return nil, fmt.Errorf("cannot read the events in %s: %w", dir, err)
		}
		highest = max(highest, n)
	}
	if len(old) > 0 {
		if err := raiseFloor(m.root, highest); err != nil {
			return nil, fmt.Errorf("cannot record the event counter before removing the trash: %w", err)
		}
	}
	return old, nil
}
