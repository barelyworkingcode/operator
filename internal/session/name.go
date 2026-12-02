// Package session runs and records the headless sessions of one node (DESIGN sections 5, 6 and 12).
package session

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const NameRule = "use a-z, 0-9 and -, starting with a letter or digit, up to 41 characters"

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// ValidName's error text is the rule, ready to use as a hint.
func ValidName(name string) error {
	if !namePattern.MatchString(name) {
		return errors.New(NameRule)
	}
	return nil
}

// autoName is "<tool>-<n>", n one above the higher of counted and the highest number any of used
// has for the tool.
func autoName(tool string, used []string, counted int) string {
	highest := counted
	prefix := tool + "-"
	for _, name := range used {
		if n, err := strconv.Atoi(strings.TrimPrefix(name, prefix)); err == nil && strings.HasPrefix(name, prefix) && n > highest {
			highest = n
		}
	}
	return fmt.Sprintf("%s%d", prefix, highest+1)
}
