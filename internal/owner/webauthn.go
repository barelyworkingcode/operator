package owner

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
)

// LocalRPID is the relying party id of a passkey made at http://localhost:<port>, and of a stored passkey with no rp_id.
const LocalRPID = "localhost"

// algES256 is the COSE id of ES256, the only algorithm the node accepts.
const algES256 = -7

// AllowCredentials formats credential ids for WebAuthn allowCredentials.
func AllowCredentials(ids []string) []map[string]string {
	allow := make([]map[string]string, len(ids))
	for i, id := range ids {
		allow[i] = map[string]string{"type": "public-key", "id": id}
	}
	return allow
}

func createOptions(challenge, rpID, userID string) map[string]any {
	return map[string]any{
		"mode": "create", "challenge": challenge, "rpId": rpID, "algs": []int{algES256},
		"user": map[string]string{"id": userID, "name": "owner", "displayName": "Owner"},
	}
}

// Registration is what the browser sends when a passkey is created. Every field but Algorithm is base64url.
// PublicKey is the SPKI key from getPublicKey(), so no CBOR is read.
type Registration struct {
	ID                string `json:"id"`
	ClientDataJSON    string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	PublicKey         string `json:"publicKey"`
	Algorithm         int    `json:"algorithm"`
}

// verifyRegistration checks a registration against the challenge and origin the node issued and
// returns the SPKI key to store. With attestation none, the client data and the RP ID hash are all it can prove.
func verifyRegistration(r Registration, challenge, rpID, origin string) ([]byte, error) {
	if _, _, err := checkCeremony("webauthn.create", r.Algorithm, r.ClientDataJSON, r.AuthenticatorData, challenge, rpID, origin); err != nil {
		return nil, err
	}
	der, err := b64(r.PublicKey)
	if err != nil {
		return nil, errors.New("publicKey is not base64url")
	}
	if err := checkP256(der); err != nil {
		return nil, err
	}
	if r.ID == "" {
		return nil, errors.New("the credential id is empty")
	}
	return der, nil
}

func checkP256(der []byte) error {
	k, err := x509.ParsePKIXPublicKey(der)
	pub, ok := k.(*ecdsa.PublicKey)
	if err != nil || !ok || pub.Curve != elliptic.P256() {
		return errors.New("publicKey is not a P-256 SPKI key")
	}
	return nil
}

func b64(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }

// Assertion is what the browser sends when a passkey signs a challenge. Every field but Algorithm is
// base64url. Signature is the DER ES256 signature over authenticatorData || SHA256(clientDataJSON).
type Assertion struct {
	ID                string `json:"id"`
	ClientDataJSON    string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	Signature         string `json:"signature"`
	Algorithm         int    `json:"algorithm"`
}

// verifyAssertion checks an assertion against the challenge and origin the node issued and the stored
// SPKI key. It returns the authenticator's sign count.
func verifyAssertion(a Assertion, spki []byte, challenge, rpID, origin string) (uint32, error) {
	cd, auth, err := checkCeremony("webauthn.get", a.Algorithm, a.ClientDataJSON, a.AuthenticatorData, challenge, rpID, origin)
	if err != nil {
		return 0, err
	}
	sig, err := b64(a.Signature)
	if err != nil {
		return 0, errors.New("signature is not base64url")
	}
	k, err := x509.ParsePKIXPublicKey(spki)
	pub, ok := k.(*ecdsa.PublicKey)
	if err != nil || !ok {
		return 0, errors.New("the stored passkey key is not valid")
	}
	cdHash := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, auth...), cdHash[:]...))
	if !ecdsa.VerifyASN1(pub, digest[:], sig) {
		return 0, errors.New("the signature does not match")
	}
	return binary.BigEndian.Uint32(auth[33:37]), nil
}

// checkCeremony runs the checks registration and assertion share, in a fixed order, and returns the
// decoded clientDataJSON and authenticatorData.
func checkCeremony(typ string, alg int, clientDataJSON, authData, challenge, rpID, origin string) (cd, auth []byte, err error) {
	if alg != algES256 {
		return nil, nil, errors.New("only ES256 (-7) is accepted")
	}
	cd, err = b64(clientDataJSON)
	if err != nil {
		return nil, nil, errors.New("clientDataJSON is not base64url")
	}
	var data struct{ Type, Challenge, Origin string }
	if json.Unmarshal(cd, &data) != nil {
		return nil, nil, errors.New("clientDataJSON is not JSON")
	}
	switch {
	case data.Type != typ:
		return nil, nil, errors.New("the ceremony type is not " + typ)
	case data.Challenge != challenge:
		return nil, nil, errors.New("the challenge does not match")
	case data.Origin != origin:
		return nil, nil, errors.New("the origin does not match")
	}
	auth, err = b64(authData)
	if err != nil || len(auth) < 37 {
		return nil, nil, errors.New("authenticatorData is not valid")
	}
	if want := sha256.Sum256([]byte(rpID)); !bytes.Equal(auth[:32], want[:]) {
		return nil, nil, errors.New("the RP ID hash does not match")
	}
	return cd, auth, nil
}
