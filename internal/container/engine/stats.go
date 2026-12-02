package engine

import (
	"fmt"
	"strconv"
	"strings"
)

var unitBytes = map[string]float64{
	"b": 1, "kb": 1e3, "mb": 1e6, "gb": 1e9, "tb": 1e12,
	"kib": 1 << 10, "mib": 1 << 20, "gib": 1 << 30, "tib": 1 << 40,
}

// parseMem reads docker's and podman's "12.3MiB" and "4GiB".
func parseMem(s string) (int64, error) {
	s = strings.TrimSpace(s)
	i := strings.IndexFunc(s, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if i <= 0 {
		return 0, fmt.Errorf("cannot read the size %q", s)
	}
	n, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, fmt.Errorf("cannot read the size %q", s)
	}
	mult, ok := unitBytes[strings.ToLower(strings.TrimSpace(s[i:]))]
	if !ok {
		return 0, fmt.Errorf("cannot read the size unit in %q", s)
	}
	return int64(n * mult), nil
}

// ParseMemUsage reads docker's and podman's "used / limit" memory column.
func ParseMemUsage(s string) (used, limit int64, err error) {
	a, b, ok := strings.Cut(s, "/")
	if !ok {
		return 0, 0, fmt.Errorf("cannot read the memory usage %q", s)
	}
	if used, err = parseMem(a); err != nil {
		return 0, 0, err
	}
	if limit, err = parseMem(b); err != nil {
		return 0, 0, err
	}
	return used, limit, nil
}
