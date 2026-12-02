// Package gitcred answers git's credential-helper protocol from an environment variable.
package gitcred

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

const maxRequest = 64 << 10

// ErrUnset means a request matched but the variable holds no usable value. The text never holds a value.
var ErrUnset = errors.New("variable is not set")

// username is what git sends to a GitHub remote beside a token.
const username = "x-access-token"

// Answer reads a `get` request and returns git's reply. answered is false when the request is not
// for this helper; out is then empty. env is the only source of the value.
func Answer(req io.Reader, env func(string) (string, bool), hosts []string, name string) (out string, answered bool, err error) {
	fields, err := readRequest(req)
	if err != nil {
		return "", false, err
	}
	host := strings.ToLower(fields["host"])
	if !hostListed(hosts, host) || !protocolAllowed(fields["protocol"], host) {
		return "", false, nil
	}
	value, ok := env(name)
	if !ok || value == "" || strings.ContainsAny(value, "\r\n\x00") {
		return "", true, fmt.Errorf("%s: %w", name, ErrUnset)
	}
	return "username=" + username + "\npassword=" + value + "\n", true, nil
}

func readRequest(r io.Reader) (map[string]string, error) {
	fields := map[string]string{}
	sc := bufio.NewScanner(io.LimitReader(r, maxRequest))
	sc.Buffer(make([]byte, 0, 4096), maxRequest)
	for sc.Scan() {
		line := strings.TrimSuffix(sc.Text(), "\r")
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			fields[k] = v
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("cannot read the request: %w", err)
	}
	return fields, nil
}

func hostListed(hosts []string, host string) bool {
	if host == "" {
		return false
	}
	for _, h := range hosts {
		if strings.ToLower(h) == host {
			return true
		}
	}
	return false
}

func protocolAllowed(protocol, host string) bool {
	switch protocol {
	case "https":
		return true
	case "http":
		return loopback(host)
	}
	return false
}

func loopback(host string) bool {
	name := host
	if strings.HasPrefix(host, "[") {
		if i := strings.Index(host, "]"); i > 0 {
			name = host[:i+1]
		}
	} else if i := strings.LastIndex(host, ":"); i >= 0 {
		name = host[:i]
	}
	return name == "127.0.0.1" || name == "[::1]" || name == "localhost"
}
