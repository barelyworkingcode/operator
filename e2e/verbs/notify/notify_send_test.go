package notify

// verb: notify send
// owns: internal/cli/notify/, internal/notify/

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

var apnsToken = strings.Repeat("ab12", 16)

func TestNotifySendOK(t *testing.T) {
	t.Parallel()
	n := notifyNode(t)
	n.MustOp(t, "notify", "send", "hello-from-test")

	t.Run("apns", func(t *testing.T) {
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		der, _ := x509.MarshalPKCS8PrivateKey(key)
		var mu sync.Mutex
		var path, auth, topic, body string
		var count int
		fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, strings.Repeat("cd34", 16)) {
				w.WriteHeader(http.StatusGone)
				_, _ = w.Write([]byte(`{"reason":"Unregistered"}`))
				return
			}
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			count, path, auth, topic, body = count+1, r.Method+" "+r.URL.Path, r.Header.Get("authorization"), r.Header.Get("apns-topic"), string(b)
			mu.Unlock()
		}))
		defer fake.Close()

		a := fx.Load(t).StartNode(t, "apns", fx.NoJoin())
		dir := filepath.Join(a.Home, ".op")
		_ = os.MkdirAll(filepath.Join(dir, "authz"), 0o700)
		_ = os.WriteFile(filepath.Join(dir, "notify.json"), []byte(`{"kind":"log","apns_key_id":"ABC123DEFG","apns_team_id":"TEAM123456","apns_url":"`+fake.URL+`"}`), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "authz", "app-push.json"), []byte(`{"push":[{"id":"0123456789abcdef","label":"iphone","device":"human-iphone","node_id":"nSEED","env":"sandbox","token":"`+apnsToken+`","created_at":"2026-12-05T10:00:00Z"}]}`), 0o600)
		a.AddSecret(t, "apns-key", string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})))
		if up := a.MustOp(t, "node", "up", "--notify").Stdout; !strings.Contains(up, "notifier: log+apns") {
			t.Fatalf("node up --notify = %q", up)
		}
		readPush := func() (int, string, string, string, string, string) {
			mu.Lock()
			c, p, au, tp, raw := count, path, auth, topic, body
			mu.Unlock()
			var payload struct {
				APS struct {
					Alert struct{ Title, Body string } `json:"alert"`
				} `json:"aps"`
			}
			if err := json.Unmarshal([]byte(raw), &payload); err != nil {
				t.Fatalf("decode apns payload %q: %v", raw, err)
			}
			return c, p, au, tp, payload.APS.Alert.Title, payload.APS.Alert.Body
		}
		var sent struct {
			Kind, Outcome string
			APNsDevices   *int `json:"apns_devices"`
		}
		a.MustOpJSON(t, &sent, "notify", "send", "hello", "--json")
		c, reqPath, reqAuth, reqTopic, title, alertBody := readPush()
		if sent.Kind != "log+apns" || sent.Outcome != "sent" || sent.APNsDevices == nil || *sent.APNsDevices != 1 || c != 1 || reqPath != "POST /3/device/"+apnsToken || reqTopic != "com.barelyworkingcode.operator" {
			t.Fatalf("send %+v, fake saw %d x %q topic %q", sent, c, reqPath, reqTopic)
		}
		if title != "[local] message" || alertBody != "hello" {
			t.Fatalf("alert = (%q, %q), want (%q, %q)", title, alertBody, "[local] message", "hello")
		}
		p := strings.Split(strings.TrimPrefix(reqAuth, "bearer "), ".")
		if len(p) != 3 {
			t.Fatalf("authorization = %q", reqAuth)
		}
		var hdr struct{ Alg, Kid string }
		var claims struct{ Iss string }
		for i, dst := range []any{&hdr, &claims} {
			raw, _ := base64.RawURLEncoding.DecodeString(p[i])
			_ = json.Unmarshal(raw, dst)
		}
		sig, _ := base64.RawURLEncoding.DecodeString(p[2])
		digest := sha256.Sum256([]byte(p[0] + "." + p[1]))
		if hdr.Alg != "ES256" || hdr.Kid != "ABC123DEFG" || claims.Iss != "TEAM123456" || len(sig) != 64 ||
			!ecdsa.Verify(&key.PublicKey, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
			t.Fatalf("jwt header %+v claims %+v does not verify with the throwaway key", hdr, claims)
		}
		a.MustOpJSON(t, &sent, "notify", "send", "--class", "epic", "all done", "--json")
		c, _, _, _, title, alertBody = readPush()
		if sent.Outcome != "sent" || c != 2 || title != "[local] epic" || alertBody != "all done" {
			t.Fatalf("epic send %+v count=%d alert=(%q, %q)", sent, c, title, alertBody)
		}
		a.MustOpJSON(t, &sent, "notify", "test", "--json")
		c, _, _, _, title, alertBody = readPush()
		if sent.Outcome != "sent" || c != 3 || title != "[local] test" || alertBody != "test from local" {
			t.Fatalf("test send %+v count=%d alert=(%q, %q)", sent, c, title, alertBody)
		}
		staleToken := strings.Repeat("cd34", 16)
		pushFile := filepath.Join(dir, "authz", "app-push.json")
		_ = os.WriteFile(pushFile, []byte(`{"push":[{"id":"0123456789abcdef","label":"iphone","device":"human-iphone","node_id":"nSEED","env":"sandbox","token":"`+apnsToken+`","created_at":"2026-12-05T10:00:00Z"},`+
			`{"id":"fedcba9876543210","label":"old-iphone","device":"human-iphone","node_id":"nOLD","env":"sandbox","token":"`+staleToken+`","created_at":"2026-12-01T10:00:00Z"}]}`), 0o600)
		a.MustOpJSON(t, &sent, "notify", "send", "after a reinstall", "--json")
		left, _ := os.ReadFile(pushFile)
		if sent.Outcome != "sent" || strings.Contains(string(left), "fedcba9876543210") || !strings.Contains(string(left), "0123456789abcdef") {
			t.Fatalf("send with a retired token %+v, app-push.json = %s", sent, left)
		}
		_ = os.WriteFile(pushFile, []byte(`{"push":[]}`), 0o600)
		if out := a.MustOp(t, "notify", "send", "hello").Stdout; !strings.Contains(out, "to 0 devices") {
			t.Fatalf("send with no registered iPhone = %q, want it to say \"to 0 devices\"", out)
		}
		var journal struct {
			Notifications []struct {
				APNsDevices *int `json:"apns_devices"`
			}
		}
		a.MustOpJSON(t, &journal, "notify", "log", "--json")
		if l := journal.Notifications; len(l) == 0 || l[len(l)-1].APNsDevices == nil || *l[len(l)-1].APNsDevices != 0 {
			t.Fatalf("notify log last line = %+v, want apns_devices 0", l)
		}
	})
}
