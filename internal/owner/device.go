package owner

import (
	"encoding/json"
	"errors"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
)

const (
	deviceTTL      = 10 * time.Minute
	maxDeviceLinks = 8
)

// DeviceLink is a minted one-time link: the token goes in the URL and nowhere else.
type DeviceLink struct {
	Token     string
	ExpiresAt time.Time
}

type deviceRec struct {
	rpID, origin, challenge, userID string
	expires                         time.Time
}

// deviceLinks holds the open links in memory only, so a node restart ends every one.
type deviceLinks struct {
	mu sync.Mutex
	m  map[string]*deviceRec
}

// DeviceError is a finish that failed in the node's own store, not in what the device sent.
type DeviceError struct{ Err error }

func (e *DeviceError) Error() string { return "could not store the passkey" }
func (e *DeviceError) Unwrap() error { return e.Err }

var errNoDeviceLink = errors.New("this link was already used or has expired")

func (m *Store) logDevice(status string, err error) {
	e := telemetry.Entry{Time: m.clock(), Level: "info", Msg: "device link " + status, Op: "authz.device", Status: "ok", Trace: telemetry.NewTrace()}
	if err != nil {
		e.Level, e.Status, e.Error = "warn", "error", err.Error()
	}
	_ = m.logger.Log(e)
}

// sweepLocked drops the expired links; the caller holds mu.
func (d *deviceLinks) sweepLocked(now time.Time) {
	for t, r := range d.m {
		if !now.Before(r.expires) {
			delete(d.m, t)
		}
	}
}

// BeginDevice mints a link that registers one passkey for rpID, at origin.
func (m *Store) BeginDevice(rpID, origin string) (DeviceLink, error) {
	if m.stateDir == "" {
		return DeviceLink{}, errors.New("this node has no state folder to keep a passkey in")
	}
	now := m.clock()
	d := &m.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sweepLocked(now)
	if len(d.m) >= maxDeviceLinks {
		return DeviceLink{}, &protocol.Error{Code: protocol.CodeFailed, Message: "8 device links are already open",
			Hint: "use one, or wait up to 10 minutes for them to expire"}
	}
	if d.m == nil {
		d.m = map[string]*deviceRec{}
	}
	link := DeviceLink{Token: randString(16), ExpiresAt: now.Add(deviceTTL)}
	d.m[link.Token] = &deviceRec{rpID: rpID, origin: origin, userID: randString(16), expires: link.ExpiresAt}
	m.logDevice("made", nil)
	return link, nil
}

// DeviceOptions starts the registration ceremony of an open link. A second call replaces the challenge.
func (m *Store) DeviceOptions(token string) (map[string]any, error) {
	d := &m.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sweepLocked(m.clock())
	r := d.m[token]
	if r == nil {
		return nil, errNoDeviceLink
	}
	r.challenge = randString(32)
	return map[string]any{
		"mode": "create", "challenge": r.challenge, "rpId": r.rpID, "algs": []int{algES256},
		"user": map[string]string{"id": r.userID, "name": "owner", "displayName": "Owner"},
	}, nil
}

// DeviceFinish verifies a registration and stores the passkey under the link's RP ID. The first finish
// spends the link, whether or not the registration is right.
func (m *Store) DeviceFinish(token string, body []byte) (err error) {
	d := &m.devices
	d.mu.Lock()
	d.sweepLocked(m.clock())
	r := d.m[token]
	delete(d.m, token)
	d.mu.Unlock()
	if r == nil {
		return errNoDeviceLink
	}
	defer func() { m.logDevice("spent", err) }()
	var reg Registration
	if r.challenge == "" {
		return errors.New("no open challenge: ask for options first")
	}
	if err := json.Unmarshal(body, &reg); err != nil {
		return errors.New("the body is not a registration")
	}
	spki, err := verifyRegistration(reg, r.challenge, r.rpID, r.origin)
	if err != nil {
		return err
	}
	m.login.storeMu.Lock()
	defer m.login.storeMu.Unlock()
	if _, err = m.addPasskey(reg.ID, r.rpID, spki); err != nil {
		return &DeviceError{err}
	}
	return nil
}
