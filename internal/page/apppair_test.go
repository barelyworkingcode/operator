package page

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

// fakeTailnet is the identity source and TLS provider for tailnet page tests.
type fakeTailnet struct {
	TLSProvider
	id    peernet.Identity
	owner string
}

func (f *fakeTailnet) WhoIs(context.Context, string) (peernet.Identity, error) { return f.id, nil }
func (f *fakeTailnet) OwnerLogin() string                                      { return f.owner }
func (*fakeTailnet) OnReady(func())                                            {}

func startStandinNode(t *testing.T, log telemetry.Logger, sendAttached bool) (chan string, func(context.Context, string) (*net.UnixConn, error)) {
	t.Helper()
	nodeControls := make(chan string, 4)
	node := serve.New(log, protocol.Caller{Role: protocol.RoleOperator})
	node.HandleBytes("terminal", func(_ context.Context, _ serve.Request, b *serve.Bytes) (any, error) {
		if sendAttached {
			_ = b.Control(map[string]any{"kind": "attached"})
		}
		for f := range b.Recv() {
			if f.Type == protocol.TypeControl {
				nodeControls <- string(f.Control)
				_ = b.Control(map[string]any{"kind": "input", "on": true})
			}
		}
		return nil, nil
	})
	sockDir, err := os.MkdirTemp("", "op")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	ln, err := net.Listen("unix", sockDir+"/n.sock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go node.Serve(context.Background(), nc, nc)
		}
	}()
	return nodeControls, func(ctx context.Context, _ string) (*net.UnixConn, error) {
		nc, err := (&net.Dialer{}).DialContext(ctx, "unix", sockDir+"/n.sock")
		if err != nil {
			return nil, err
		}
		return nc.(*net.UnixConn), nil
	}
}

func dialTestWS(t *testing.T, addr, host, origin, devID, devKey string) (*bufio.Reader, net.Conn, string) {
	t.Helper()
	c, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	hdrs := ""
	if devID != "" {
		hdrs = fmt.Sprintf("Op-Device: %s\r\nOp-Device-Key: %s\r\n", devID, devKey)
	}
	fmt.Fprintf(c, "GET /ws HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\n%s\r\n",
		host, origin, base64.StdEncoding.EncodeToString(make([]byte, 16)), hdrs)
	r := bufio.NewReader(c)
	line, _ := r.ReadString('\n')
	return r, c, line
}

func wsSend(t *testing.T, c net.Conn, v any) {
	t.Helper()
	p, _ := json.Marshal(v)
	h := []byte{0x81, 0x80 | 126, byte(len(p) >> 8), byte(len(p)), 0, 0, 0, 0}
	if _, err := c.Write(append(h, p...)); err != nil {
		t.Fatal(err)
	}
}

// wsFrame reads the payload of the next unmasked server frame.
func wsFrame(t *testing.T, r *bufio.Reader) []byte {
	t.Helper()
	h := make([]byte, 2)
	_, _ = io.ReadFull(r, h)
	n := int(h[1] & 0x7f)
	if n == 126 {
		_, _ = io.ReadFull(r, h)
		n = int(h[0])<<8 | int(h[1])
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		t.Fatal(err)
	}
	return p
}

func wsEvent(t *testing.T, r *bufio.Reader) map[string]any {
	t.Helper()
	for {
		var a struct{ Event map[string]any }
		if _ = json.Unmarshal(wsFrame(t, r), &a); a.Event != nil {
			return a.Event
		}
	}
}

// tok is a 64-hex APNs device token.
var tok = strings.Repeat("ab12", 16)

func TestAppPairOK(t *testing.T) {
	const rpID, host = "node1.tailnet.ts.net", "node1.tailnet.ts.net:8443"
	origin, enc := "https://"+host, base64.RawURLEncoding
	dir := t.TempDir()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	spki, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	_ = os.MkdirAll(dir+"/authz", 0o700)
	pk, _ := json.Marshal(map[string]any{"passkeys": []owner.Passkey{{ID: "k1", RPID: rpID, PublicKey: enc.EncodeToString(spki)}}})
	_ = os.WriteFile(dir+"/authz/passkeys.json", pk, 0o600)
	log := telemetry.Unavailable(nil)
	st := owner.New(owner.Options{StateDir: dir, Logger: log})
	nodeControls, dialNode := startStandinNode(t, log, false)
	ft := &fakeTailnet{id: peernet.Identity{Device: "human-iphone", Login: "me@x", ID: "nIPHONE"}, owner: "me@x"}
	s := NewService(Options{StateDir: dir, Store: secret.NewFileStore(dir), Logger: log, Passkeys: st, TLS: ft, DialNode: dialNode})
	s.tls = tlsHosts{name: rpID, tlsPort: 8443, tailnetPort: 8443}
	s.cfg.TailnetSignInDevices = []string{"human-iphone"}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(s.serveHTTP))
	srv.Config.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
		return context.WithValue(ctx, tailnetCtxKey{}, true)
	}
	srv.StartTLS()
	defer srv.Close()
	client := srv.Client()
	do := func(method, path string, body []byte) (int, []byte) {
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
		req.Host = host
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}

	approve, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	approvePub, _ := approve.PublicKey.Bytes()
	pairBody, _ := json.Marshal(map[string]string{"approve_pub": enc.EncodeToString(approvePub)})
	code, b := do(http.MethodPost, "/app/pair", pairBody)
	var info struct{ Flow, Code, URL, Label string }
	_ = json.Unmarshal(b, &info)
	if code != 200 || !strings.HasPrefix(info.URL, origin+"/login/") || info.Label != "human-iphone" {
		t.Fatalf("begin: %d %s", code, b)
	}
	_, b = do(http.MethodPost, "/login/"+info.Code+"/options", nil)
	var opt struct{ Challenge string }
	_ = json.Unmarshal(b, &opt)
	cd, _ := json.Marshal(map[string]string{"type": "webauthn.get", "challenge": opt.Challenge, "origin": origin})
	rpHash := sha256.Sum256([]byte(rpID))
	ad := append(append([]byte{}, rpHash[:]...), 0x05, 0, 0, 0, 1)
	h := sha256.Sum256(cd)
	dig := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, key, dig[:])
	body, _ := json.Marshal(map[string]any{"id": "k1", "clientDataJSON": enc.EncodeToString(cd), "authenticatorData": enc.EncodeToString(ad), "signature": enc.EncodeToString(sig), "algorithm": -7})
	if code, b := do(http.MethodPost, "/login/"+info.Code+"/finish", body); code != 200 {
		t.Fatalf("tap: %d %s", code, b)
	}
	code, b = do(http.MethodGet, "/app/pair/"+info.Flow, nil)
	var paired owner.AppPairStatus
	_ = json.Unmarshal(b, &paired)
	if code != 200 || paired.State != "paired" || paired.DeviceKey == "" {
		t.Fatalf("poll: %d %s", code, b)
	}

	r, c, line := dialTestWS(t, srv.Listener.Addr().String(), host, origin, paired.DeviceID, paired.DeviceKey)
	defer c.Close()
	if !strings.Contains(line, "101") {
		t.Fatalf("paired /ws: %q", line)
	}
	ask, out, err := st.BeginAsk(protocol.Caller{Role: protocol.RoleChief, Session: "chief"}, "mcp.add", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	msg := sha256.Sum256([]byte("op-app-ask/1\n" + ask.ID))
	askSig, _ := ecdsa.SignASN1(rand.Reader, approve, msg[:])
	yesBody, _ := json.Marshal(map[string]string{"signature": enc.EncodeToString(askSig)})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/app/asks/"+ask.ID+"/yes", bytes.NewReader(yesBody))
	req.Host = host
	req.Header.Set("Op-Device", paired.DeviceID)
	req.Header.Set("Op-Device-Key", paired.DeviceKey)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || (<-out).Answer != owner.AskYes {
		t.Fatalf("app yes: %d", resp.StatusCode)
	}

	// A terminal take from the app needs the approve key's signature over the stream's challenge.
	for line, _ := r.ReadString('\n'); line != "\r\n"; line, _ = r.ReadString('\n') {
	}
	take := func(sig string) {
		wsSend(t, c, map[string]any{"id": "t1", "type": "control", "control": map[string]string{"kind": "take", "signature": sig}})
	}
	wsSend(t, c, map[string]any{"id": "t1", "node": "local", "method": "terminal", "params": map[string]string{"name": "sh-1"}})
	first := wsEvent(t, r)
	take("")
	refused := wsEvent(t, r)
	if first["kind"] != "take_challenge" || refused["kind"] != "take_challenge" || refused["error"] == nil || refused["challenge"] == first["challenge"] {
		t.Fatalf("unsigned take: %v then %v", first, refused)
	}
	takeMsg := sha256.Sum256([]byte("op-app-take/1\n" + refused["challenge"].(string)))
	takeSig, _ := ecdsa.SignASN1(rand.Reader, approve, takeMsg[:])
	take(enc.EncodeToString(takeSig))
	if next, got, on := wsEvent(t, r), <-nodeControls, wsEvent(t, r); next["kind"] != "take_challenge" || next["error"] != nil || got != `{"kind":"take"}` || on["on"] != true {
		t.Fatalf("signed take: %v, node got %s, then %v", next, got, on)
	}
	pushReq, _ := http.NewRequest(http.MethodPut, srv.URL+"/app/push", strings.NewReader(`{"token":"`+tok+`","env":"sandbox"}`))
	pushReq.Host = host
	pushReq.Header.Set("Op-Device", paired.DeviceID)
	pushReq.Header.Set("Op-Device-Key", paired.DeviceKey)
	pushResp, err := client.Do(pushReq)
	if err != nil {
		t.Fatal(err)
	}
	pushResp.Body.Close()
	listed := func() string {
		res, err := s.appsHandler(context.Background(), serve.Request{})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(res)
		return string(b)
	}
	if got := listed(); pushResp.StatusCode != 200 || !strings.Contains(got, `"env":"sandbox"`) || strings.Contains(got, tok) {
		t.Fatalf("app push: %d, page.apps = %s", pushResp.StatusCode, got)
	}
	params, _ := json.Marshal(map[string]string{"id": paired.DeviceID})
	res, err := s.appsRmHandler(context.Background(), serve.Request{Params: params})
	if err != nil || res.(map[string]string)["removed"] != paired.DeviceID {
		t.Fatalf("page.apps.rm: %v %v", res, err)
	}
	if got := listed(); !strings.Contains(got, `"push":[]`) {
		t.Fatalf("page.apps after rm = %s, want no push", got)
	}
	if _, err := io.ReadAll(r); err != nil && !strings.Contains(err.Error(), "closed") && !strings.Contains(err.Error(), "reset") {
		t.Fatalf("socket after rm: %v", err)
	}
	if _, c2, line := dialTestWS(t, srv.Listener.Addr().String(), host, origin, paired.DeviceID, paired.DeviceKey); !strings.Contains(line, "401") {
		c2.Close()
		t.Fatalf("removed key: %q", line)
	} else {
		c2.Close()
	}
}

func TestTailnetHumanDirectOK(t *testing.T) {
	const rpID, host = "node1.tailnet.ts.net", "node1.tailnet.ts.net:8443"
	origin := "https://" + host
	dir := t.TempDir()
	log := telemetry.Unavailable(nil)
	st := owner.New(owner.Options{StateDir: dir, Logger: log})
	nodeControls, dialNode := startStandinNode(t, log, true)
	ft := &fakeTailnet{id: peernet.Identity{Device: "human-iphone", ID: "nIPHONE", Tags: []string{protocol.TagHuman}}, owner: "me@x"}
	s := NewService(Options{StateDir: dir, Store: secret.NewFileStore(dir), Logger: log, Passkeys: st, TLS: ft, DialNode: dialNode})
	s.tls = tlsHosts{name: rpID, tlsPort: 8443, tailnetPort: 8443}
	tailnetSrv := httptest.NewUnstartedServer(http.HandlerFunc(s.serveHTTP))
	tailnetSrv.Config.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
		return context.WithValue(ctx, tailnetCtxKey{}, true)
	}
	tailnetSrv.StartTLS()
	defer tailnetSrv.Close()
	lanSrv := httptest.NewTLSServer(http.HandlerFunc(s.serveHTTP))
	defer lanSrv.Close()

	do := func(srv *httptest.Server, method, path string) int {
		req, _ := http.NewRequest(method, srv.URL+path, nil)
		req.Host = host
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	doBody := func(method, body string) int {
		req, _ := http.NewRequest(method, tailnetSrv.URL+"/app/push", strings.NewReader(body))
		req.Host = host
		resp, err := tailnetSrv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	ownerDevice := peernet.Identity{Device: "human-mac", Login: "me@x", ID: "nMAC"}
	var grantAsk owner.Ask
	for _, id := range []peernet.Identity{ft.id, ownerDevice} {
		ft.id = id
		if code := do(tailnetSrv, http.MethodGet, "/"); code != 200 {
			t.Fatalf("%s direct GET /: %d", id.Device, code)
		}
		r, c, line := dialTestWS(t, tailnetSrv.Listener.Addr().String(), host, origin, "", "")
		defer c.Close()
		if !strings.Contains(line, "101") {
			t.Fatalf("%s direct /ws: %q", id.Device, line)
		}
		for line, _ := r.ReadString('\n'); line != "\r\n"; line, _ = r.ReadString('\n') {
		}

		// Ordinary ask succeeds directly without Op-Device headers or signature; release-grant ask stays 409 on /app/asks.
		ask, out, err := st.BeginAsk(protocol.Caller{Role: protocol.RoleChief, Session: "chief"}, "mcp.add", nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if code := do(tailnetSrv, http.MethodPost, "/app/asks/"+ask.ID+"/yes"); code != 200 || (<-out).Answer != owner.AskYes {
			t.Fatalf("%s direct ordinary ask yes: %d", id.Device, code)
		}
		grantAsk, _, err = st.BeginAsk(protocol.Caller{Role: protocol.RoleChief, Session: "chief"}, "login.begin", json.RawMessage(fmt.Sprintf(`{"kind":"release_grant","repo":%q}`, dir)), "")
		if err != nil {
			t.Fatal(err)
		}
		if code := do(tailnetSrv, http.MethodPost, "/app/asks/"+grantAsk.ID+"/yes"); code != 409 {
			t.Fatalf("%s direct release-grant ask yes = %d, want 409", id.Device, code)
		}
		// On the device's own page socket, the app's Allow approves the release grant with no passkey.
		wsSend(t, c, map[string]any{"id": "g1", "method": "approve", "params": map[string]string{"id": grantAsk.ID, "kind": "yes"}})
		var reply struct {
			ID     string
			Result struct{ Answer string }
			Error  *struct{ Message string }
		}
		for reply.ID != "g1" {
			if err := json.Unmarshal(wsFrame(t, r), &reply); err != nil {
				t.Fatal(err)
			}
		}
		if reply.Error != nil || reply.Result.Answer != owner.AskYes {
			t.Fatalf("%s approve yes on a release-grant ask over the page socket: %+v", id.Device, reply)
		}
		if g := st.ReleaseGrantStatus(); g == nil || !g.Active || g.MaxReleases != owner.ReleaseGrantMaxReleases {
			t.Fatalf("%s release grant after the device's yes = %+v, want active", id.Device, g)
		}

		if code := doBody(http.MethodPut, `{"token":"`+tok+`","env":"sandbox"}`); code != 200 {
			t.Fatalf("%s direct PUT /app/push: %d", id.Device, code)
		}
		if got, _ := st.AppPushes(); len(got) != 1 || got[0].Device != id.Device {
			t.Fatalf("%s pushes after PUT = %+v", id.Device, got)
		}
		if code := doBody(http.MethodDelete, ""); code != 200 {
			t.Fatalf("%s direct DELETE /app/push: %d", id.Device, code)
		}
		if got, _ := st.AppPushes(); len(got) != 0 {
			t.Fatalf("%s pushes after DELETE = %+v", id.Device, got)
		}

		// Terminal take succeeds without take_challenge or approve-key signature.
		wsSend(t, c, map[string]any{"id": "t1", "node": "local", "method": "terminal", "params": map[string]string{"name": "sh-1"}})
		if attached := wsEvent(t, r); attached["kind"] != "attached" {
			t.Fatalf("%s expected attached, got %v", id.Device, attached)
		}
		wsSend(t, c, map[string]any{"id": "t1", "type": "control", "control": map[string]string{"kind": "take"}})
		if got, on := <-nodeControls, wsEvent(t, r); got != `{"kind":"take"}` || on["kind"] != "input" || on["on"] != true {
			t.Fatalf("%s direct take: node got %s, event %v", id.Device, got, on)
		}
	}

	// Refusals: non-human-<label>, shared-in, LAN listener (no tailnetCtxKey), and owner devices that fail closed.
	for _, tc := range []struct {
		name, owner string
		srv         *httptest.Server
		id          peernet.Identity
	}{
		{"non-human hostname", "me@x", tailnetSrv, peernet.Identity{Device: "iphone", ID: "nIPHONE", Tags: []string{protocol.TagHuman}}},
		{"shared device", "me@x", tailnetSrv, peernet.Identity{Device: "human-iphone", ID: "nIPHONE", Tags: []string{protocol.TagHuman}, Shared: true}},
		{"LAN listener", "me@x", lanSrv, peernet.Identity{Device: "human-iphone", ID: "nIPHONE", Tags: []string{protocol.TagHuman}}},
		{"owner login unset", "", tailnetSrv, peernet.Identity{Device: "human-mac", ID: "nMAC"}},
		{"owner device not human-<label>", "me@x", tailnetSrv, peernet.Identity{Device: "macbook", Login: "me@x", ID: "nMAC"}},
		{"other login", "me@x", tailnetSrv, peernet.Identity{Device: "human-mac", Login: "other@x", ID: "nMAC"}},
		{"shared owner device", "me@x", tailnetSrv, peernet.Identity{Device: "human-mac", Login: "me@x", ID: "nMAC", Shared: true}},
	} {
		ft.id, ft.owner = tc.id, tc.owner
		_, rc, rline := dialTestWS(t, tc.srv.Listener.Addr().String(), host, origin, "", "")
		rc.Close()
		if !strings.Contains(rline, "401") {
			t.Fatalf("%s /ws: %q, want 401", tc.name, rline)
		}
	}
	if code := do(lanSrv, http.MethodPost, "/app/asks/"+grantAsk.ID+"/yes"); code != 401 {
		t.Fatalf("LAN /app/asks/yes = %d, want 401", code)
	}
}
