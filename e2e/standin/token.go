package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"strconv"
)

// tokenFDEnv names the descriptor that carries the launch secret.
const tokenFDEnv = "CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR"

// fdDigest is the SHA-256 of the value read from the descriptor that
// tokenFDEnv names, or "" when none was named or the descriptor held nothing.
// The stand-in keeps the digest and never the value, and writes the value
// nowhere.
var fdDigest string

func digest(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// readTokenFD reads the descriptor named by tokenFDEnv to EOF and returns the
// SHA-256 of what it held, as hex. It returns "" when the variable is unset,
// names no descriptor, or the descriptor was empty.
func readTokenFD() string {
	n, err := strconv.Atoi(os.Getenv(tokenFDEnv))
	if err != nil || n < 3 {
		return ""
	}
	f := os.NewFile(uintptr(n), "token")
	if f == nil {
		return ""
	}
	b, err := io.ReadAll(f)
	f.Close()
	if err != nil || len(b) == 0 {
		return ""
	}
	return digest(string(b))
}

func tokenDigestReply() string {
	if fdDigest == "" {
		return "fd:none"
	}
	return "fd:" + fdDigest
}

func envDigestReply(name string) string {
	if v, ok := os.LookupEnv(name); ok {
		return "env:" + name + ":" + digest(v)
	}
	return "env:" + name + ":unset"
}
