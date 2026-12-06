package owner

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// CredentialEnv names the variable that carries an owner's login token at a terminal. A session's
// harness gets none: the node rates a session by its name.
const CredentialEnv = "OP_CREDENTIAL"

const credPrefix = "opc1."

const (
	kindLogin = "login"
	kindPage  = "page"
)

type claims struct {
	Kind string `json:"kind"`
	Node string `json:"node"`
	Boot string `json:"boot"`
	GUID string `json:"guid"`
	Role string `json:"role"`
	IAT  int64  `json:"iat"`
	EXP  int64  `json:"exp"`
	JTI  string `json:"jti"`
}

func (m *Store) sign(payload string) string {
	mac := hmac.New(sha256.New, m.key)
	mac.Write([]byte(credPrefix + payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (m *Store) mintToken(c claims) (token, jti string, err error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	c.Node, c.Boot, c.JTI = m.nodeID, m.boot, hex.EncodeToString(raw[:])
	b, err := json.Marshal(c)
	if err != nil {
		return "", "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(b)
	return credPrefix + payload + "." + m.sign(payload), c.JTI, nil
}

// MintPage signs the credential the node's own page presents in its hello. It has no expiry and
// stops giving proof when the node run ends, because the boot key does. It returns "" when the
// node has no node id.
func (m *Store) MintPage() string {
	if m.nodeID == "" {
		return ""
	}
	tok, _, _ := m.mintToken(claims{Kind: kindPage, IAT: m.clock().Unix()})
	return tok
}

// Verify checks a login or page credential: its kind (`login` or `page`), the guid a login holds and its jti. A login's
// limits are checked by UseLogin, once the caller is known to hold it.
func (m *Store) Verify(cred string) (kind, guid, jti string, ok bool) {
	c, ok := m.verify(cred)
	return c.Kind, c.GUID, c.JTI, ok
}

// verify checks the signature, the node, the boot. A login's signature is checked here; its limits are not. Any failure gives ok false and no reason: a caller learns nothing.
func (m *Store) verify(cred string) (c claims, ok bool) {
	rest, found := strings.CutPrefix(cred, credPrefix)
	if !found || m.nodeID == "" {
		return c, false
	}
	payload, sig, found := strings.Cut(rest, ".")
	if !found {
		return c, false
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	want, _ := base64.RawURLEncoding.DecodeString(m.sign(payload))
	if err != nil || !hmac.Equal(got, want) {
		return c, false
	}
	b, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || json.Unmarshal(b, &c) != nil {
		return claims{}, false
	}
	if c.Node != m.nodeID || c.Boot != m.boot {
		return claims{}, false
	}
	switch c.Kind {
	case kindLogin:
		return c, true // the limits are checked by useLogin, once the caller is known to hold it
	case kindPage:
		return c, true
	}
	return claims{}, false
}
