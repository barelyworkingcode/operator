package peerworkers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/session"
)

const fileName = "peer-workers.json"

type Mount = session.WorkerMount

type Record struct {
	Host    string  `json:"host"`
	Node    string  `json:"node"`
	Name    string  `json:"name"`
	Image   string  `json:"image"`
	Runtime string  `json:"runtime"`
	Mounts  []Mount `json:"mounts"`
}

func Put(stateDir string, r Record) error {
	if err := hosts.ValidName(r.Host); err != nil {
		return err
	}
	return update(stateDir, func(records map[string]Record) bool {
		records[r.Host] = r
		return true
	})
}

func Find(stateDir, host string) (Record, bool, error) {
	records, err := load(stateDir)
	r, ok := records[host]
	return r, ok, err
}

func Remove(stateDir, host string) error {
	return update(stateDir, func(records map[string]Record) bool {
		if _, ok := records[host]; !ok {
			return false
		}
		delete(records, host)
		return true
	})
}

func load(stateDir string) (map[string]Record, error) {
	records := make(map[string]Record)
	data, err := os.ReadFile(filepath.Join(stateDir, fileName))
	if errors.Is(err, os.ErrNotExist) {
		return records, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("read %s: %w", fileName, err)
	}
	if records == nil {
		return nil, fmt.Errorf("%s must contain an object", fileName)
	}
	return records, nil
}

func update(stateDir string, change func(map[string]Record) bool) error {
	unlock, err := projecthost.Lock(context.Background(), stateDir)
	if err != nil {
		return err
	}
	defer unlock()
	records, err := load(stateDir)
	if err != nil || !change(records) {
		return err
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(stateDir, fileName), append(data, '\n'), 0o600)
}
