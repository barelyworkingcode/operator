package page

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// A hand-written WebSocket (RFC 6455) of the smallest subset a browser needs: text frames, close,
// ping and pong, no extensions and no subprotocols.

const (
	wsGUID       = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	maxWSMessage = 1 << 20
	pingEvery    = 30 * time.Second
	idleLimit    = 2*pingEvery + 15*time.Second

	opCont   = 0x0
	opText   = 0x1
	opBinary = 0x2
	opClose  = 0x8
	opPing   = 0x9
	opPong   = 0xA

	closeNormal   = 1000
	closeProtocol = 1002
	closeType     = 1003
	closeBadData  = 1007
	closeTooBig   = 1009
)

type wsConn struct {
	c  net.Conn
	br *bufio.Reader

	mu     sync.Mutex // serialises writes
	closed bool
}

// upgrade answers the handshake and takes over the connection. On a bad handshake it has already
// written the HTTP error and returns an error.
func upgrade(w http.ResponseWriter, r *http.Request) (*wsConn, error) {
	fail := func(code int, msg string) (*wsConn, error) {
		http.Error(w, msg, code)
		return nil, errors.New(msg)
	}
	switch {
	case r.Method != http.MethodGet:
		return fail(http.StatusMethodNotAllowed, "a WebSocket opens with GET")
	case !headerHas(r.Header, "Connection", "upgrade") || !headerHas(r.Header, "Upgrade", "websocket"):
		return fail(http.StatusBadRequest, "not a WebSocket upgrade")
	case r.Header.Get("Sec-WebSocket-Version") != "13":
		w.Header().Set("Sec-WebSocket-Version", "13")
		return fail(http.StatusUpgradeRequired, "this WebSocket speaks version 13")
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if raw, err := base64.StdEncoding.DecodeString(key); err != nil || len(raw) != 16 {
		return fail(http.StatusBadRequest, "bad Sec-WebSocket-Key")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		return fail(http.StatusInternalServerError, "this connection cannot be taken over")
	}
	c, rw, err := hj.Hijack()
	if err != nil {
		return nil, fmt.Errorf("take over the connection: %w", err)
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	resp := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		base64.StdEncoding.EncodeToString(sum[:]) + "\r\n"
	for _, h := range []string{"Content-Security-Policy", "Referrer-Policy", "X-Content-Type-Options"} {
		if v := w.Header().Get(h); v != "" {
			resp += h + ": " + v + "\r\n"
		}
	}
	_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err = rw.WriteString(resp + "\r\n"); err == nil {
		err = rw.Flush()
	}
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("write the handshake: %w", err)
	}
	_ = c.SetWriteDeadline(time.Time{})
	return &wsConn{c: c, br: rw.Reader}, nil
}

func headerHas(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// readText returns the next text message, answering pings and the close handshake on the way. It
// returns io.EOF once the peer has closed.
func (w *wsConn) readText() ([]byte, error) {
	var msg []byte
	inMessage := false
	for {
		_ = w.c.SetReadDeadline(time.Now().Add(idleLimit))
		fin, op, payload, err := w.readFrame()
		if err != nil {
			var pe *protocolError
			if errors.As(err, &pe) {
				w.close(pe.code)
			}
			return nil, err
		}
		switch op {
		case opPing:
			_ = w.write(opPong, payload)
		case opPong:
		case opClose:
			w.close(closeNormal)
			return nil, io.EOF
		case opText, opBinary, opCont:
			switch {
			case op == opBinary:
				w.close(closeType)
				return nil, &protocolError{closeType, "binary frames are not accepted"}
			case op == opCont && !inMessage, op != opCont && inMessage:
				w.close(closeProtocol)
				return nil, &protocolError{closeProtocol, "unexpected frame order"}
			}
			inMessage = true
			if len(msg)+len(payload) > maxWSMessage {
				w.close(closeTooBig)
				return nil, &protocolError{closeTooBig, "message too large"}
			}
			msg = append(msg, payload...)
			if fin {
				if !utf8.Valid(msg) {
					w.close(closeBadData)
					return nil, &protocolError{closeBadData, "text is not UTF-8"}
				}
				return msg, nil
			}
		default:
			w.close(closeProtocol)
			return nil, &protocolError{closeProtocol, "reserved opcode"}
		}
	}
}

type protocolError struct {
	code int
	msg  string
}

func (e *protocolError) Error() string { return "websocket: " + e.msg }

func (w *wsConn) readFrame() (fin bool, op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(w.br, h[:]); err != nil {
		return
	}
	fin, op = h[0]&0x80 != 0, h[0]&0x0f
	if h[0]&0x70 != 0 {
		return false, 0, nil, &protocolError{closeProtocol, "reserved bits set"}
	}
	if h[1]&0x80 == 0 {
		return false, 0, nil, &protocolError{closeProtocol, "client frame not masked"}
	}
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(w.br, b[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(w.br, b[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if op >= opClose && (!fin || n > 125) {
		return false, 0, nil, &protocolError{closeProtocol, "bad control frame"}
	}
	if n > maxWSMessage {
		return false, 0, nil, &protocolError{closeTooBig, "frame too large"}
	}
	var mask [4]byte
	if _, err = io.ReadFull(w.br, mask[:]); err != nil {
		return
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(w.br, payload); err != nil {
		return
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return
}

func (w *wsConn) writeText(b []byte) error { return w.write(opText, b) }

func (w *wsConn) write(op byte, payload []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return net.ErrClosed
	}
	hdr := []byte{0x80 | op}
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xffff:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	_ = w.c.SetWriteDeadline(time.Now().Add(20 * time.Second))
	if _, err := w.c.Write(append(hdr, payload...)); err != nil {
		w.closed = true
		_ = w.c.Close()
		return err
	}
	return nil
}

// close sends a close frame once and ends the connection.
func (w *wsConn) close(code int) {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		_ = w.c.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_, _ = w.c.Write([]byte{0x80 | opClose, 2, byte(code >> 8), byte(code)})
	}
	w.mu.Unlock()
	_ = w.c.Close()
}

// keepAlive pings until done closes.
func (w *wsConn) keepAlive(done <-chan struct{}) {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			if w.write(opPing, nil) != nil {
				return
			}
		case <-done:
			return
		}
	}
}
