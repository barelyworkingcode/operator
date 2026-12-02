package owner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
)

const passkeysFile = "passkeys.json"

// Passkey is one enrolled credential. PublicKey is base64url SPKI.
type Passkey struct {
	ID        string `json:"id"`
	RPID      string `json:"rp_id"`
	PublicKey string `json:"public_key"`
	SignCount uint32 `json:"sign_count"`
	Label     string `json:"label"`
	CreatedAt string `json:"created_at"`
}

type passkeyDoc struct {
	Passkeys []Passkey `json:"passkeys"`
}

func (m *Store) passkeyPath() string { return filepath.Join(m.stateDir, "authz", passkeysFile) }

func (m *Store) readPasskeys() (passkeyDoc, error) {
	var doc passkeyDoc
	b, err := os.ReadFile(m.passkeyPath())
	if errors.Is(err, os.ErrNotExist) {
		return doc, nil
	}
	if err != nil {
		return doc, fmt.Errorf("read %s: %w", m.passkeyPath(), err)
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return doc, fmt.Errorf("%s is not valid: %w", m.passkeyPath(), err)
	}
	return doc, nil
}

// HoldsPasskey reports whether the node has an enrolled passkey. A file it cannot read counts as held,
// so a damaged store never opens enrolment to a caller with no login.
func (m *Store) HoldsPasskey() bool {
	if m.stateDir == "" {
		return false
	}
	doc, err := m.readPasskeys()
	return err != nil || len(doc.Passkeys) > 0
}

// addPasskey stores a passkey. The caller holds storeMu.
func (m *Store) addPasskey(id, rpID string, spki []byte) (Passkey, error) {
	doc, err := m.readPasskeys()
	if err != nil {
		return Passkey{}, err
	}
	for _, p := range doc.Passkeys {
		if p.ID == id {
			return Passkey{}, errors.New("this passkey is already enrolled")
		}
	}
	p := Passkey{ID: id, RPID: rpID, PublicKey: b64enc(spki), Label: fmt.Sprintf("passkey %d", len(doc.Passkeys)+1),
		CreatedAt: m.clock().UTC().Format(time.RFC3339)}
	doc.Passkeys = append(doc.Passkeys, p)
	if err := writeAuthzDoc(m.passkeyPath(), doc); err != nil {
		return Passkey{}, err
	}
	return p, nil
}

// useAssertion verifies an assertion against the enrolled passkey it names and records its sign count.
// A count that does not rise is a cloned authenticator, unless both counts are zero.
func (m *Store) useAssertion(a Assertion, challenge, rpID, origin string) error {
	m.login.storeMu.Lock()
	defer m.login.storeMu.Unlock()
	doc, err := m.readPasskeys()
	if err != nil {
		return errors.New("could not read the passkeys")
	}
	for i, p := range doc.Passkeys {
		if p.ID != a.ID {
			continue
		}
		if storedRPID(p) != rpID {
			return errors.New("this passkey belongs to another host name")
		}
		spki, err := b64(p.PublicKey)
		if err != nil {
			return errors.New("the stored passkey is not valid")
		}
		count, err := verifyAssertion(a, spki, challenge, rpID, origin)
		if err != nil {
			return err
		}
		if (count != 0 || p.SignCount != 0) && count <= p.SignCount {
			return errors.New("the sign count did not rise")
		}
		doc.Passkeys[i].SignCount = count
		return writeAuthzDoc(m.passkeyPath(), doc)
	}
	return errors.New("this passkey is not enrolled")
}

// storedRPID is the host a passkey was made for; a file written before rp_id was set counts as localhost.
func storedRPID(p Passkey) string {
	if p.RPID == "" {
		return LocalRPID
	}
	return p.RPID
}

// PasskeyIDsFor lists the ids of the passkeys stored for rpID, for the allowCredentials of a sign-in.
func (m *Store) PasskeyIDsFor(rpID string) []string {
	doc, _ := m.readPasskeys()
	ids := make([]string, 0, len(doc.Passkeys))
	for _, p := range doc.Passkeys {
		if storedRPID(p) == rpID {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

// VerifyAssertion checks a finish body (an Assertion) against an enrolled passkey, the challenge, the RP ID and the
// origin the caller issued, and records the sign count. It mints no login: the page sets its own cookie.
func (m *Store) VerifyAssertion(body []byte, challenge, rpID, origin string) error {
	var a Assertion
	if err := json.Unmarshal(body, &a); err != nil {
		return errors.New("the body is not an assertion")
	}
	return m.useAssertion(a, challenge, rpID, origin)
}

// writeAuthzDoc writes v as indented JSON to path, making the authz folder first.
func writeAuthzDoc(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create the authz folder: %w", err)
	}
	return atomicfile.Write(path, append(b, '\n'), 0o600)
}
