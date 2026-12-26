package owner

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
)

// AppPair is the device a pairing is for; NodeID is Tailscale's stable node id. ApprovePub is the device's
// approve key (base64url SEC1 P-256 point) or "", kept only when the owner's tap completes the pairing.
type AppPair struct{ Device, Label, NodeID, ApprovePub string }

// AppPairStatus is the answer of one poll of a pairing.
type AppPairStatus struct {
	State     string `json:"state"` // open | paired | expired | failed | cancelled
	ExpiresAt string `json:"expires_at,omitempty"`
	Error     string `json:"error,omitempty"`
	DeviceID  string `json:"device_id,omitempty"`
	DeviceKey string `json:"device_key,omitempty"` // paired only, this answer only
	Label     string `json:"label,omitempty"`
}

// AppDevice is a paired app as listed.
type AppDevice struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Device    string `json:"device"`
	NodeID    string `json:"node_id"`
	CreatedAt string `json:"created_at"`
}

type appDeviceRec struct {
	AppDevice
	KeyHash    string `json:"key_hash"`
	ApprovePub string `json:"approve_pub,omitempty"`
}

type appDeviceFile struct {
	Devices []appDeviceRec `json:"devices"`
}

// BeginAppPair begins a login flow on the page's HTTPS address only; the tap pairs the device instead of minting a login.
func (m *Store) BeginAppPair(p AppPair) (FlowInfo, error) {
	if p.NodeID == "" {
		return FlowInfo{}, errors.New("an app pairing needs the device's stable node id")
	}
	return m.beginFlow("login", "", "", true, "", "", &p)
}

// WaitAppPair waits for the pairing to end or ctx to finish; ctx ending answers "open" and leaves the flow be.
func (m *Store) WaitAppPair(ctx context.Context, flowID, nodeID string) (AppPairStatus, error) {
	f, err := m.flow(flowID)
	if err != nil || f.pair == nil || nodeID == "" || f.pair.NodeID != nodeID {
		return AppPairStatus{}, &protocol.Error{Code: protocol.CodeNotFound, Message: "no pairing " + flowID}
	}
	select {
	case <-f.done:
	case <-ctx.Done():
		return AppPairStatus{State: FlowOpen, ExpiresAt: f.status().ExpiresAt}, nil
	}
	m.login.mu.Lock()
	_, ok := m.login.flows[flowID]
	delete(m.login.flows, flowID)
	m.login.mu.Unlock()
	if !ok { // another poll collected it
		return AppPairStatus{}, &protocol.Error{Code: protocol.CodeNotFound, Message: "no pairing " + flowID}
	}
	st := f.status()
	if st.State != FlowLoggedIn {
		return AppPairStatus{State: st.State, Error: st.Error}, nil
	}
	id, key, err := m.addAppDevice(*f.pair)
	if err != nil {
		return AppPairStatus{}, err
	}
	return AppPairStatus{State: "paired", DeviceID: id, DeviceKey: key, Label: f.pair.Label}, nil
}

func (m *Store) appDevicesPath() string {
	return filepath.Join(m.stateDir, "authz", "app-devices.json")
}

func (m *Store) readAppDevices() (appDeviceFile, error) {
	var f appDeviceFile
	b, err := os.ReadFile(m.appDevicesPath())
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("read %s: %w", m.appDevicesPath(), err)
	}
	return f, nil
}

func hashAppKey(key string) string {
	h := sha256.Sum256([]byte(key))
	return b64enc(h[:])
}

func (m *Store) addAppDevice(p AppPair) (id, key string, err error) {
	var idb [8]byte
	if _, err = rand.Read(idb[:]); err != nil {
		return "", "", err
	}
	id = hex.EncodeToString(idb[:])
	kb := make([]byte, 32)
	if _, err = rand.Read(kb); err != nil {
		return "", "", err
	}
	key = b64enc(kb)
	m.login.storeMu.Lock()
	defer m.login.storeMu.Unlock()
	f, err := m.readAppDevices()
	if err != nil {
		return "", "", err
	}
	f.Devices = append(f.Devices, appDeviceRec{
		AppDevice:  AppDevice{ID: id, Label: p.Label, Device: p.Device, NodeID: p.NodeID, CreatedAt: stamp(m.clock())},
		KeyHash:    hashAppKey(key),
		ApprovePub: p.ApprovePub,
	})
	if err = atomicfile.WriteJSON(m.appDevicesPath(), f, 0o600); err != nil {
		return "", "", err
	}
	m.logAppDevice("app device paired: " + id + " " + p.Label)
	return id, key, nil
}

func (m *Store) logAppDevice(msg string) {
	_ = m.logger.Log(telemetry.Entry{Time: m.clock(), Level: "info", Msg: msg, Op: "authz.app", Status: "ok", Trace: telemetry.NewTrace()})
}

// AppDevices lists the paired apps; [] when none.
func (m *Store) AppDevices() ([]AppDevice, error) {
	m.login.storeMu.Lock()
	defer m.login.storeMu.Unlock()
	f, err := m.readAppDevices()
	if err != nil {
		return nil, err
	}
	out := make([]AppDevice, 0, len(f.Devices))
	for _, d := range f.Devices {
		out = append(out, d.AppDevice)
	}
	return out, nil
}

// RemoveAppDevice ends a paired app's key.
func (m *Store) RemoveAppDevice(id string) error {
	m.login.storeMu.Lock()
	defer m.login.storeMu.Unlock()
	f, err := m.readAppDevices()
	if err != nil {
		return err
	}
	kept := f.Devices[:0]
	nodeID := ""
	for _, d := range f.Devices {
		if d.ID != id {
			kept = append(kept, d)
		} else {
			nodeID = d.NodeID
		}
	}
	if len(kept) == len(f.Devices) {
		return &protocol.Error{Code: protocol.CodeNotFound, Message: "no paired app " + id}
	}
	f.Devices = kept
	if err := atomicfile.WriteJSON(m.appDevicesPath(), f, 0o600); err != nil {
		return err
	}
	if err := m.dropAppPush(func(r AppPush) bool { return r.NodeID == nodeID }); err != nil {
		return err
	}
	m.logAppDevice("app device removed: " + id)
	return nil
}

// CheckAppDevice reports whether id names a paired app holding key, on the tailnet node nodeID it paired from.
func (m *Store) CheckAppDevice(id, key, nodeID string) bool {
	m.login.storeMu.Lock()
	f, err := m.readAppDevices()
	m.login.storeMu.Unlock()
	if err != nil || key == "" || nodeID == "" {
		return false
	}
	want := hashAppKey(key)
	for _, d := range f.Devices {
		if d.ID == id {
			return subtle.ConstantTimeCompare([]byte(d.KeyHash), []byte(want)) == 1 && d.NodeID == nodeID
		}
	}
	return false
}

// AppApprovePub returns the approve key the paired app id enrolled, or "" when it has none.
func (m *Store) AppApprovePub(id string) string {
	m.login.storeMu.Lock()
	f, err := m.readAppDevices()
	m.login.storeMu.Unlock()
	if err != nil {
		return ""
	}
	for _, d := range f.Devices {
		if d.ID == id {
			return d.ApprovePub
		}
	}
	return ""
}
