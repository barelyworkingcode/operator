package session

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const countersFile = "counters.json"

// counters is <sessions>/counters.json. Names holds the highest auto-name number issued for each
// tool, so a name whose folder is gone is not issued again.
type counters struct {
	Names    map[string]int `json:"names"`
	SeqFloor int            `json:"seq_floor"`
}

// readCounters treats a missing file as empty.
func readCounters(root string) (counters, error) {
	var c counters
	err := readJSON(filepath.Join(root, countersFile), &c)
	if errors.Is(err, fs.ErrNotExist) {
		return counters{}, nil
	}
	if err != nil {
		return counters{}, err
	}
	return c, nil
}

// issue records n as the highest number issued for tool. The caller holds the Manager lock.
func (c counters) issue(root, tool string, n int) error {
	next := c
	next.Names = make(map[string]int, len(c.Names)+1)
	for k, v := range c.Names {
		next.Names[k] = v
	}
	next.Names[tool] = n
	if err := os.MkdirAll(root, dirMode); err != nil {
		return fmt.Errorf("create %s: %w", root, err)
	}
	return writeJSON(filepath.Join(root, countersFile), next)
}

// raiseFloor records n as the highest event number a session that leaves the node used, so a
// restart does not issue it again. The caller holds the Manager lock.
func raiseFloor(root string, n int) error {
	c, err := readCounters(root)
	if err != nil {
		return err
	}
	if n <= c.SeqFloor {
		return nil
	}
	c.SeqFloor = n
	if c.Names == nil {
		c.Names = map[string]int{}
	}
	if err := os.MkdirAll(root, dirMode); err != nil {
		return fmt.Errorf("create %s: %w", root, err)
	}
	return writeJSON(filepath.Join(root, countersFile), c)
}
