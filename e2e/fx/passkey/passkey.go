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

type options struct {
	Mode      string `json:"mode"`
	Challenge string `json:"challenge"`
}

func post(u string, body any, out any) error {
	b, _ := json.Marshal(body)
	resp, err := http.Post(u, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("node answered %d: %s", resp.StatusCode, bytes.TrimSpace(data))
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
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
	if err := post(flowURL+"/options", struct{}{}, &o); err != nil {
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
	return post(flowURL+"/finish", map[string]any{
		"id": credID, "clientDataJSON": enc.EncodeToString(clientData("webauthn.create", o.Challenge, org)),
		"authenticatorData": enc.EncodeToString(ad), "publicKey": enc.EncodeToString(spki), "algorithm": -7,
	}, nil)
}

// Login runs the get ceremony; counter must exceed the stored sign count.
func Login(flowURL string, key *ecdsa.PrivateKey, credID string, counter uint32) error {
	org, err := origin(flowURL)
	if err != nil {
		return err
	}
	var o options
	if err := post(flowURL+"/options", struct{}{}, &o); err != nil {
		return err
	}
	if o.Mode != "get" {
		return fmt.Errorf("flow asked for %q, not get", o.Mode)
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
		return err
	}
	return post(flowURL+"/finish", map[string]any{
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
