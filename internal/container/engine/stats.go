package engine

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

var byteUnits = map[string]float64{
	"b": 1, "kb": 1e3, "mb": 1e6, "gb": 1e9, "tb": 1e12, "pb": 1e15,
	"kib": 1 << 10, "mib": 1 << 20, "gib": 1 << 30, "tib": 1 << 40, "pib": 1 << 50,
}

// parseBytes reads decimal ("1.234GB", "1e+06B") or binary ("12.3MiB", "4GiB") byte sizes.
func parseBytes(s string) (int64, error) {
	s = strings.TrimSpace(s)
	i := len(strings.TrimRightFunc(s, unicode.IsLetter))
	num, err := strconv.ParseFloat(strings.TrimSpace(s[:i]), 64)
	unit, ok := byteUnits[strings.ToLower(s[i:])]
	if err != nil || !ok {
		return 0, fmt.Errorf("cannot read the size %q", s)
	}
	return int64(math.Round(num * unit)), nil
}

// ParseMemUsage reads docker's and podman's "used / limit" memory column.
func ParseMemUsage(s string) (used, limit int64, err error) {
	a, b, ok := strings.Cut(s, "/")
	if !ok {
		return 0, 0, fmt.Errorf("cannot read the memory usage %q", s)
	}
	if used, err = parseBytes(a); err != nil {
		return 0, 0, err
	}
	if limit, err = parseBytes(b); err != nil {
		return 0, 0, err
	}
	return used, limit, nil
}
