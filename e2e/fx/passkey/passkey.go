// Package passkey is a software ES256 WebAuthn authenticator. It runs the real login ceremony
// against a node's /login/<code> routes; the node verifies it exactly as it verifies a browser.
package passkey

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

const rpID = "localhost"

var enc = base64.RawURLEncoding

// NewKey makes a P-256 key and a random credential id.
func NewKey() (*ecdsa.PrivateKey, string, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", err
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, "", err
	}
	return k, enc.EncodeToString(id), nil
}

// StoredKey is an enrolled ES256 passkey record stored on disk as JSON.
type StoredKey struct {
	Key     []byte `json:"key"`
	CredID  string `json:"credential_id"`
	Counter uint32 `json:"counter"`
}

// NewStoredKey generates a P-256 key and credential id wrapped as a StoredKey ready for SaveKey.
func NewStoredKey() (*StoredKey, *ecdsa.PrivateKey, error) {
	k, id, err := NewKey()
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return nil, nil, err
	}
	return &StoredKey{Key: der, CredID: id}, k, nil
}

// LoadKey reads a StoredKey from path and parses its ECDSA private key.
func LoadKey(path string) (*StoredKey, *ecdsa.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var st StoredKey
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, nil, err
	}
	key, err := x509.ParseECPrivateKey(st.Key)
	if err != nil {
		return nil, nil, err
	}
	return &st, key, nil
}

// SaveKey writes st to path with mode 0o600, creating parent directories if needed.
func SaveKey(path string, st *StoredKey) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

type options struct {
	Mode      string `json:"mode"`
	Challenge string `json:"challenge"`
}

func post(u string, body, out any) ([]*http.Cookie, error) {
	b, _ := json.Marshal(body)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Post(u, "application/json", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("node answered %d: %s", resp.StatusCode, bytes.TrimSpace(data))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return nil, err
		}
	}
	return resp.Cookies(), nil
}

func origin(flowURL string) (string, error) {
	u, err := url.Parse(flowURL)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("bad flow url")
	}
	return "http://" + u.Host, nil
}

func clientData(typ, challenge, origin string) []byte {
	b, _ := json.Marshal(map[string]string{"type": typ, "challenge": challenge, "origin": origin})
	return b
}

// Enroll runs the create ceremony on a flow url (http://localhost:<port>/login/<code>).
func Enroll(flowURL string, key *ecdsa.PrivateKey, credID string) error {
	org, err := origin(flowURL)
	if err != nil {
		return err
	}
	var o options
	if _, err := post(flowURL+"/options", struct{}{}, &o); err != nil {
		return err
	}
	if o.Mode != "create" {
		return fmt.Errorf("flow asked for %q, not create", o.Mode)
	}
	id, err := enc.DecodeString(credID)
	if err != nil {
		return err
	}
	spki, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return err
	}
	rp := sha256.Sum256([]byte(rpID))
	ad := append([]byte{}, rp[:]...)
	ad = append(ad, 0x45, 0, 0, 0, 0) // UP|UV|AT, signCount 0
	ad = append(ad, make([]byte, 16)...)
	ad = binary.BigEndian.AppendUint16(ad, uint16(len(id)))
	ad = append(ad, id...)
	ad = append(ad, coseKey(&key.PublicKey)...)
	_, err = post(flowURL+"/finish", map[string]any{
		"id": credID, "clientDataJSON": enc.EncodeToString(clientData("webauthn.create", o.Challenge, org)),
		"authenticatorData": enc.EncodeToString(ad), "publicKey": enc.EncodeToString(spki), "algorithm": -7,
	}, nil)
	return err
}

// Login runs the get ceremony; counter must exceed the stored sign count.
func Login(flowURL string, key *ecdsa.PrivateKey, credID string, counter uint32) error {
	_, err := LoginCookies(flowURL, key, credID, counter)
	return err
}

// LoginCookies runs the get ceremony against routeURL (<route>/options and <route>/finish)
// and returns the cookies set by the finish response.
func LoginCookies(routeURL string, key *ecdsa.PrivateKey, credID string, counter uint32) ([]*http.Cookie, error) {
	org, err := origin(routeURL)
	if err != nil {
		return nil, err
	}
	var o options
	if _, err := post(routeURL+"/options", struct{}{}, &o); err != nil {
		return nil, err
	}
	if o.Mode != "get" || o.Challenge == "" {
		return nil, fmt.Errorf("flow asked for %q (challenge set %v), not get", o.Mode, o.Challenge != "")
	}
	rp := sha256.Sum256([]byte(rpID))
	ad := append([]byte{}, rp[:]...)
	ad = append(ad, 0x05) // UP|UV
	ad = binary.BigEndian.AppendUint32(ad, counter)
	cd := clientData("webauthn.get", o.Challenge, org)
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return nil, err
	}
	return post(routeURL+"/finish", map[string]any{
		"id": credID, "clientDataJSON": enc.EncodeToString(cd), "authenticatorData": enc.EncodeToString(ad),
		"signature": enc.EncodeToString(sig), "algorithm": -7,
	}, nil)
}

// coseKey is the CBOR COSE_Key of an ES256 public key.
func coseKey(p *ecdsa.PublicKey) []byte {
	x, y := p.X.FillBytes(make([]byte, 32)), p.Y.FillBytes(make([]byte, 32))
	b := []byte{0xa5, 0x01, 0x02, 0x03, 0x26, 0x20, 0x01, 0x21, 0x58, 0x20}
	b = append(b, x...)
	b = append(b, 0x22, 0x58, 0x20)
	return append(b, y...)
}
