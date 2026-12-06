package authz

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

func randHex(nBytes int, what string) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	return hex.EncodeToString(b), nil
}

// NewGUID makes a session identity: 32 lowercase hex characters from crypto/rand.
func NewGUID() (string, error) {
	return randHex(16, "make a session guid")
}
