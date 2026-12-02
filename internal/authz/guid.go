package authz

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// NewGUID makes a session identity: 32 lowercase hex characters from crypto/rand.
func NewGUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("make a session guid: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}
