package owner

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/protocol"
)

// AppPush is one device's APNs registration. Token is left out of page.apps.
type AppPush struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Device    string `json:"device"`
	NodeID    string `json:"node_id"` // tailnet stable id; one record per node
	Env       string `json:"env"`     // sandbox | production
	Token     string `json:"token,omitempty"`
	CreatedAt string `json:"created_at"`
}

type appPushFile struct {
	Push []AppPush `json:"push"`
}

func (m *Store) appPushPath() string {
	return filepath.Join(m.stateDir, "authz", "app-push.json")
}

func (m *Store) readAppPush() (appPushFile, error) {
	var f appPushFile
	b, err := os.ReadFile(m.appPushPath())
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("read %s: %w", m.appPushPath(), err)
	}
	return f, nil
}

// SetAppPush replaces the record of p.NodeID; the id and creation time are minted here.
func (m *Store) SetAppPush(p AppPush) error {
	var idb [8]byte
	if _, err := rand.Read(idb[:]); err != nil {
		return err
	}
	p.ID = hex.EncodeToString(idb[:])
	p.CreatedAt = stamp(m.clock())
	m.login.storeMu.Lock()
	defer m.login.storeMu.Unlock()
	f, err := m.readAppPush()
	if err != nil {
		return err
	}
	kept := f.Push[:0]
	for _, r := range f.Push {
		if r.NodeID != p.NodeID {
			kept = append(kept, r)
		}
	}
	f.Push = append(kept, p)
	if err := atomicfile.WriteJSON(m.appPushPath(), f, 0o600); err != nil {
		return err
	}
	m.logAppDevice("app push registered: " + p.ID + " " + p.Label)
	return nil
}

// RemoveAppPushNode drops the record of nodeID; none is fine.
func (m *Store) RemoveAppPushNode(nodeID string) error {
	m.login.storeMu.Lock()
	defer m.login.storeMu.Unlock()
	return m.dropAppPush(func(r AppPush) bool { return r.NodeID == nodeID })
}

// RemoveAppPush drops the record with the id; an unknown id is not_found.
func (m *Store) RemoveAppPush(id string) error {
	m.login.storeMu.Lock()
	defer m.login.storeMu.Unlock()
	f, err := m.readAppPush()
	if err != nil {
		return err
	}
	for _, r := range f.Push {
		if r.ID == id {
			return m.dropAppPush(func(r AppPush) bool { return r.ID == id })
		}
	}
	return &protocol.Error{Code: protocol.CodeNotFound, Message: "no push registration " + id}
}

// dropAppPush removes every record match holds; the caller holds storeMu.
func (m *Store) dropAppPush(match func(AppPush) bool) error {
	f, err := m.readAppPush()
	if err != nil {
		return err
	}
	kept := f.Push[:0]
	for _, r := range f.Push {
		if !match(r) {
			kept = append(kept, r)
		}
	}
	if len(kept) == len(f.Push) {
		return nil
	}
	f.Push = kept
	if err := atomicfile.WriteJSON(m.appPushPath(), f, 0o600); err != nil {
		return err
	}
	m.logAppDevice("app push removed")
	return nil
}

// AppPushes lists the registrations with their tokens; [] when none.
func (m *Store) AppPushes() ([]AppPush, error) {
	m.login.storeMu.Lock()
	defer m.login.storeMu.Unlock()
	f, err := m.readAppPush()
	if err != nil {
		return nil, err
	}
	if f.Push == nil {
		return []AppPush{}, nil
	}
	return f.Push, nil
}
