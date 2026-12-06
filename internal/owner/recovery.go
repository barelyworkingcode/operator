package owner

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/protocol"
)

const recoveryFile = "recovery.json"

// recoveryDoc is all the node keeps of a recovery code: a salt and a salted hash, never the code.
type recoveryDoc struct {
	Salt      string `json:"salt"`
	Hash      string `json:"hash"`
	CreatedAt string `json:"created_at"`
}

func (m *Store) recoveryPath() string { return filepath.Join(m.stateDir, "authz", recoveryFile) }

func (m *Store) readRecovery() (recoveryDoc, error) {
	var doc recoveryDoc
	b, err := os.ReadFile(m.recoveryPath())
	if err != nil {
		return doc, err
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return doc, fmt.Errorf("%s is not valid: %w", m.recoveryPath(), err)
	}
	return doc, nil
}

// HoldsRecovery reports whether the node has a recovery code. A file it cannot read counts as held.
func (m *Store) HoldsRecovery() bool {
	if m.stateDir == "" {
		return false
	}
	_, err := m.readRecovery()
	return err == nil || !errors.Is(err, os.ErrNotExist)
}

// normalizeCode drops the grouping and the case, so the code reads the same however it was typed.
func normalizeCode(code string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "", "\t", "", "\r", "", "\n", "").Replace(code))
}

func hashCode(salt []byte, code string) []byte {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(normalizeCode(code)))
	return h.Sum(nil)
}

// newRecovery replaces the recovery code and returns the new one. The code is returned to the caller
// to print once; only its salted hash reaches the disk. It ends the old code.
func (m *Store) newRecovery() (string, error) {
	if m.stateDir == "" {
		return "", errors.New("this node has no state folder to keep a recovery code in")
	}
	var raw [16]byte
	var salt [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	if _, err := rand.Read(salt[:]); err != nil {
		return "", err
	}
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])
	var groups []string
	for len(s) > 4 {
		groups, s = append(groups, s[:4]), s[4:]
	}
	code := strings.Join(append(groups, s), "-")
	if err := atomicfile.WriteJSON(m.recoveryPath(), recoveryDoc{Salt: b64enc(salt[:]), Hash: b64enc(hashCode(salt[:], code)),
		CreatedAt: m.clock().UTC().Format(time.RFC3339)}, 0o600); err != nil {
		return "", err
	}
	return code, nil
}

// NewRecovery makes the caller's next recovery code and ends the old one.
func (m *Store) NewRecovery() (string, error) {
	m.login.storeMu.Lock()
	defer m.login.storeMu.Unlock()
	return m.newRecovery()
}

// checkRecovery is true when code is the current recovery code. It returns the hash it matched so a
// flow can tell at its end that the code was not replaced meanwhile.
func (m *Store) checkRecovery(code string) (string, bool) {
	doc, err := m.readRecovery()
	if err != nil {
		return "", false
	}
	salt, err1 := b64(doc.Salt)
	want, err2 := b64(doc.Hash)
	if err1 != nil || err2 != nil {
		return "", false
	}
	return doc.Hash, subtle.ConstantTimeCompare(hashCode(salt, code), want) == 1
}

var errBadRecovery = &protocol.Error{Code: protocol.CodeFailed, Message: "the recovery code is not right", Hint: "check the code printed at enrolment, or ask the operator for op owner recovery --new"}

// spendRecovery ends the recovery code a recover flow was begun with and makes the next one. It fails when
// another flow spent the code first. The caller holds storeMu.
func (m *Store) spendRecovery(hash string) (string, error) {
	doc, err := m.readRecovery()
	if err != nil || subtle.ConstantTimeCompare([]byte(doc.Hash), []byte(hash)) != 1 {
		return "", errors.New("the recovery code was already used")
	}
	return m.newRecovery()
}
