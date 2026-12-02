package owner_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
)

func TestSessionLoginTailnetFlow(t *testing.T) {
	const rpID, origin = "node1.tailnet.ts.net", "https://node1.tailnet.ts.net:8443"
	dir, enc := t.TempDir(), base64.RawURLEncoding
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	badKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	spki, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	_ = os.MkdirAll(dir+"/authz", 0o700)
	pk, _ := json.Marshal(map[string]any{"passkeys": []owner.Passkey{{ID: "k1", RPID: rpID, PublicKey: enc.EncodeToString(spki)}}})
	_ = os.WriteFile(dir+"/authz/passkeys.json", pk, 0o600)
	s := owner.New(owner.Options{StateDir: dir, Logger: telemetry.Unavailable(nil)})
	s.SetFlowBase(func() (string, string, bool) { return rpID, origin, true })
	rpHash := sha256.Sum256([]byte(rpID))
	var count byte
	begin := func() (owner.FlowInfo, error) { return s.BeginFlow("login", "", "", true) }
	run := func(k *ecdsa.PrivateKey, id string) (owner.FlowInfo, owner.FlowStatus) {
		info, err := begin()
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan owner.FlowStatus, 1)
		go func() { st, _ := s.WaitFlow(context.Background(), info.Flow); done <- st }()
		rec := httptest.NewRecorder()
		s.ServeFlow(rec, httptest.NewRequest(http.MethodPost, origin+"/login/"+info.Code+"/options", nil))
		var opt struct{ Challenge string }
		_ = json.Unmarshal(rec.Body.Bytes(), &opt)
		cd, _ := json.Marshal(map[string]string{"type": "webauthn.get", "challenge": opt.Challenge, "origin": origin})
		count++
		ad := append(append([]byte{}, rpHash[:]...), 0x05, 0, 0, 0, count)
		h := sha256.Sum256(cd)
		dig := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
		sig, _ := ecdsa.SignASN1(rand.Reader, k, dig[:])
		body, _ := json.Marshal(map[string]any{"id": id, "clientDataJSON": enc.EncodeToString(cd), "authenticatorData": enc.EncodeToString(ad), "signature": enc.EncodeToString(sig), "algorithm": -7})
		s.ServeFlow(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, origin+"/login/"+info.Code+"/finish", bytes.NewReader(body)))
		return info, <-done
	}
	if info, st := run(key, "k1"); !strings.HasPrefix(info.URL, origin+"/login/") || st.State != owner.FlowLoggedIn || !strings.HasPrefix(st.Token, "opc1.") {
		t.Fatalf("tailnet login: url=%q state=%q hasToken=%v", info.URL, st.State, st.Token != "")
	}
	begin = func() (owner.FlowInfo, error) { return s.BeginShellLogin("g-shell") }
	if _, st := run(key, "k1"); st.State != owner.FlowLoggedIn || st.Token != "" {
		t.Fatalf("shell login: state=%q hasToken=%v", st.State, st.Token != "")
	}
	if _, ok := s.SessionLogin("g-shell"); !ok {
		t.Fatal("shell login: no session login for g-shell after the tap")
	}
	s.EndSessionLogin("g-shell")
	if _, ok := s.SessionLogin("g-shell"); ok {
		t.Fatal("shell login: session login for g-shell outlived EndSessionLogin")
	}
	begin = func() (owner.FlowInfo, error) { return s.BeginFlow("login", "", "", true) }
	if _, bad := run(badKey, "bad"); bad.State != owner.FlowFailed || bad.Token != "" {
		t.Fatalf("unenrolled login: state=%q hasToken=%v", bad.State, bad.Token != "")
	}
	s.SetFlowBase(func() (string, string, bool) {
		return "other.tailnet.ts.net", "https://other.tailnet.ts.net:8443", true
	})
	if _, err := s.BeginFlow("login", "", "", true); err == nil {
		t.Fatal("missing tailnet passkey: got nil error")
	} else if pe, ok := err.(*protocol.Error); !ok || pe.Code != protocol.CodeFailed || !strings.Contains(pe.Hint, "op owner passkey") {
		t.Fatalf("missing tailnet passkey: got err=%v", err)
	}
}
