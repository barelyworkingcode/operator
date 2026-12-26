package release

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed op-release-signer.pub.pem
var signerPEM string

// linkedSigner replaces signerPEM when a test build links one in. It is no environment variable, so nothing
// redirects the trust of a running node.
var linkedSigner string

// SumsSigned reports whether the folder of files is an intact release that holds each of them: SHA256SUMS.sig is
// the pinned key's signature of SHA256SUMS, every file SHA256SUMS lists has the hash it states, and it lists
// every one of files. files are absolute paths.
func SumsSigned(files []string) bool {
	if len(files) == 0 {
		return false
	}
	dir := filepath.Dir(files[0])
	sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return false
	}
	sig, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS.sig"))
	if err != nil || !signedByPin(sums, sig) {
		return false
	}
	listed := map[string]bool{}
	for line := range strings.Lines(string(sums)) {
		want, name, _ := strings.Cut(strings.TrimSpace(line), "  ")
		path := filepath.Join(dir, name)
		b, err := os.ReadFile(path)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != want {
			return false
		}
		listed[path] = true
	}
	for _, f := range files {
		if !listed[filepath.Clean(f)] {
			return false
		}
	}
	return true
}

func signedByPin(data, sig []byte) bool {
	text := signerPEM
	if linkedSigner != "" {
		text = linkedSigner
	}
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return false
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return false
	}
	pub, ok := key.(*rsa.PublicKey)
	sum := sha256.Sum256(data)
	return ok && rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) == nil
}
