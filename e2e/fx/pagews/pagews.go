// Package pagews is a page client without a browser: it signs in to a node's page with the fixture passkey
// (the node verifies the assertion exactly as it does for a browser) and sends one request over /ws.
// It lets a CLI-package test use the door the page's buttons use. A page test with a browser does not need it.
package pagews

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

var enc = base64.RawURLEncoding

// Error is the error object of an answer frame.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
}

// Client is a signed-in page session of one node. It holds no connection between calls.
type Client struct {
	base   string // http://localhost:<port>
	cookie string // name=value of the passkey cookie
	next   int
}

type storedKey struct {
	Key     []byte `json:"key"`
	CredID  string `json:"credential_id"`
	Counter uint32 `json:"counter"`
}

// SignIn runs the page's passkey sign-in on node n, which must serve the page (op node up --page) and hold the
// passkey `fixture login` enrolled. The sign count in the key file is advanced and saved, so a later fixture
// login on the same node still passes.
func SignIn(t testing.TB, n *fx.Node) *Client {
	t.Helper()
	port := pagePort(t, n)
	base := fmt.Sprintf("http://localhost:%d", port)
	keyFile := filepath.Join(n.Home, ".optest", "passkey.json")
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatalf("pagews: read the passkey file of %s: %v", n.Name, err)
	}
	var st storedKey
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("pagews: parse the passkey file of %s: %v", n.Name, err)
	}
	key, err := x509.ParseECPrivateKey(st.Key)
	if err != nil {
		t.Fatalf("pagews: parse the passkey of %s: %v", n.Name, err)
	}
	var opts struct {
		Mode      string `json:"mode"`
		Challenge string `json:"challenge"`
	}
	if _, err := postJSON(base+"/signin/options", struct{}{}, &opts); err != nil {
		t.Fatalf("pagews: sign-in options of %s: %v", n.Name, err)
	}
	if opts.Mode != "get" || opts.Challenge == "" {
		t.Fatalf("pagews: %s asked for mode %q with challenge set %v, want get", n.Name, opts.Mode, opts.Challenge != "")
	}
	st.Counter++
	cd, _ := json.Marshal(map[string]string{"type": "webauthn.get", "challenge": opts.Challenge, "origin": base})
	rp := sha256.Sum256([]byte("localhost"))
	ad := append(append([]byte{}, rp[:]...), 0x05) // UP|UV
	ad = binary.BigEndian.AppendUint32(ad, st.Counter)
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	cookies, err := postJSON(base+"/signin/finish", map[string]any{
		"id": st.CredID, "clientDataJSON": enc.EncodeToString(cd), "authenticatorData": enc.EncodeToString(ad),
		"signature": enc.EncodeToString(sig), "algorithm": -7,
	}, nil)
	if err != nil {
		t.Fatalf("pagews: sign-in of %s: %v", n.Name, err)
	}
	if out, err := json.Marshal(st); err == nil {
		_ = os.WriteFile(keyFile, out, 0o600)
	}
	for _, c := range cookies {
		if c.Value != "" {
			return &Client{base: base, cookie: c.Name + "=" + c.Value}
		}
	}
	t.Fatalf("pagews: sign-in of %s set no cookie", n.Name)
	return nil
}

func pagePort(t testing.TB, n *fx.Node) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(n.Home, ".op", "page.json"))
	if err != nil {
		t.Fatalf("pagews: %s does not serve the page (page.json): %v", n.Name, err)
	}
	var pg struct {
		Port int `json:"port"`
	}
	if err := json.Unmarshal(b, &pg); err != nil || pg.Port == 0 {
		t.Fatalf("pagews: page.json of %s has no port", n.Name)
	}
	return pg.Port
}

func postJSON(u string, body, out any) ([]*http.Cookie, error) {
	b, _ := json.Marshal(body)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Post(u, "application/json", strings.NewReader(string(b)))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("node answered %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return nil, err
		}
	}
	return resp.Cookies(), nil
}

// Call sends one request frame {id, node, method, params} on a new socket and waits up to 15 seconds for the answer
// frame that carries its id; frames for other ids are skipped. It returns the raw answer: result on success, or the error
// object. The raw frame text is returned too, so a test can look for what it must not hold.
func (c *Client) Call(t testing.TB, node, method string, params any) (result json.RawMessage, werr *Error, raw string) {
	t.Helper()
	c.next++
	id := fmt.Sprintf("pagews-%d", c.next)
	req, _ := json.Marshal(map[string]any{"id": id, "node": node, "method": method, "params": params})
	conn, br := c.dial(t)
	defer conn.Close()
	deadline := time.Now().Add(15 * time.Second)
	_ = conn.SetDeadline(deadline)
	if err := writeText(conn, req); err != nil {
		t.Fatalf("pagews: send %s to node %s: %v", method, node, err)
	}
	for {
		msg, err := readText(conn, br)
		if err != nil {
			t.Fatalf("pagews: waiting for the answer to %s on node %s (id %s): %v", method, node, id, err)
		}
		var a struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *Error          `json:"error"`
		}
		if json.Unmarshal(msg, &a) != nil || strings.Trim(string(a.ID), `"`) != id {
			continue
		}
		return a.Result, a.Error, string(msg)
	}
}

func (c *Client) dial(t testing.TB) (net.Conn, *bufio.Reader) {
	t.Helper()
	u, _ := url.Parse(c.base)
	conn, err := net.DialTimeout("tcp", u.Host, 10*time.Second)
	if err != nil {
		t.Fatalf("pagews: dial %s: %v", u.Host, err)
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	var k [16]byte
	rand.Read(k[:])
	fmt.Fprintf(conn, "GET /ws HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nCookie: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\n\r\n",
		u.Host, c.base, c.cookie, base64.StdEncoding.EncodeToString(k[:]))
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		conn.Close()
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("pagews: the page refused the socket: status %d, err %v", code, err)
	}
	return conn, br
}

// writeText sends one masked text frame (a client must mask).
func writeText(w io.Writer, p []byte) error {
	hdr := []byte{0x81}
	switch n := len(p); {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n < 1<<16:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	var mask [4]byte
	rand.Read(mask[:])
	hdr = append(hdr, mask[:]...)
	body := make([]byte, len(p))
	for i := range p {
		body[i] = p[i] ^ mask[i%4]
	}
	_, err := w.Write(append(hdr, body...))
	return err
}

// readText returns the next text message, joining fragments and skipping control frames.
func readText(w io.Writer, br *bufio.Reader) ([]byte, error) {
	var msg []byte
	for {
		var h [2]byte
		if _, err := io.ReadFull(br, h[:]); err != nil {
			return nil, err
		}
		fin, op, n := h[0]&0x80 != 0, h[0]&0x0f, uint64(h[1]&0x7f)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(br, b[:]); err != nil {
				return nil, err
			}
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(br, b[:]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(b[:])
		}
		if n > 1<<21 {
			return nil, fmt.Errorf("frame of %d bytes", n)
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(br, payload); err != nil {
			return nil, err
		}
		switch op {
		case 0x8:
			return nil, io.EOF
		case 0x9:
			// a pong must be masked like any client frame
			var mask [4]byte
			rand.Read(mask[:])
			out := append([]byte{0x8a, 0x80 | byte(len(payload))}, mask[:]...)
			for i := range payload {
				out = append(out, payload[i]^mask[i%4])
			}
			if len(payload) < 126 {
				_, _ = w.Write(out)
			}
		case 0x1, 0x0:
			msg = append(msg, payload...)
			if fin {
				return msg, nil
			}
		}
	}
}
