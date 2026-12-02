package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// Revision is the SHA-256 over each file, sorted bytewise by path: the path, NUL, the decimal length, NUL,
// the bytes. It hashes verbatim bytes (no newline change, no mode, no time) and prints as 64 lowercase hex.
func Revision(files []File) string {
	h := sha256.New()
	for _, f := range sortedFiles(files) {
		h.Write([]byte(f.Path))
		h.Write([]byte{0})
		h.Write([]byte(strconv.Itoa(len(f.Data))))
		h.Write([]byte{0})
		h.Write(f.Data)
	}
	return hex.EncodeToString(h.Sum(nil))
}
