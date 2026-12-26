package main

import (
	"errors"
	"fmt"
	"strings"
)

const (
	humanPrefix    = "human-"
	nodePrefix     = "op-"
	maxHostnameLen = 63
)

// ValidateHostname enforces DESIGN.md §1.3: the embedded app device must be
// named human-<label> and must never start with op- (which op treats as a node).
func ValidateHostname(hostname string) error {
	if hostname == "" {
		return errors.New("hostname is required (must be human-<label>)")
	}
	lower := strings.ToLower(hostname)
	if lower == "op" || strings.HasPrefix(lower, nodePrefix) {
		return fmt.Errorf("hostname %q is forbidden: app devices must never start with %q", hostname, nodePrefix)
	}
	if !strings.HasPrefix(hostname, humanPrefix) {
		return fmt.Errorf("hostname %q must start with %q", hostname, humanPrefix)
	}
	if len(hostname) > maxHostnameLen {
		return fmt.Errorf("hostname %q exceeds %d characters", hostname, maxHostnameLen)
	}
	label := strings.TrimPrefix(hostname, humanPrefix)
	if label == "" {
		return fmt.Errorf("hostname %q must include a non-empty label after %q", hostname, humanPrefix)
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return fmt.Errorf("hostname %q label must not start or end with '-'", hostname)
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isDigit && c != '-' {
			return fmt.Errorf("hostname %q contains invalid character %q (use lowercase a-z, 0-9, or '-')", hostname, c)
		}
	}
	return nil
}
