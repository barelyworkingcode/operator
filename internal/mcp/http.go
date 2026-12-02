package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/secret"
)

const (
	httpNotifyTimeout = 10 * time.Second
	httpCallTimeout   = 5 * time.Minute
	httpCloseTimeout  = 3 * time.Second
	sessionHeader     = "Mcp-Session-Id"
	versionHeader     = "MCP-Protocol-Version"
)

type httpConn struct {
	entry  Entry
	store  secret.Store
	client *http.Client
	ctx    context.Context
	cancel context.CancelCauseFunc

	mu      sync.Mutex
	next    int64
	session string
	version string
}

func (sv *server) httpSession(ctx context.Context, store secret.Store) (time.Duration, error) {
	if err := Validate(sv.entry); err != nil {
		sv.setDown(err.Error())
		return 0, err
	}
	sessionCtx, cancel := context.WithCancelCause(ctx)
	c := &httpConn{
		entry: sv.entry, store: store, ctx: sessionCtx, cancel: cancel, version: protocolVersion,
		client: &http.Client{
			Transport: http.DefaultTransport.(*http.Transport).Clone(),
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	defer c.close()
	defer cancel(nil)

	hctx, stop := context.WithTimeout(sessionCtx, handshakeLimit)
	tools, schema, err := handshake(hctx, c)
	stop()
	if err != nil {
		sv.setDown(err.Error())
		return 0, err
	}
	sv.setReady(c, tools, schema)
	sv.log("info", "mcp "+sv.entry.Name+" ready", nil)
	readyAt := time.Now()

	<-sessionCtx.Done()
	err = context.Cause(sessionCtx)
	sv.setDown(err.Error())
	return time.Since(readyAt), err
}

func (c *httpConn) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if c.ctx.Err() != nil {
		return nil, ErrDown
	}
	ctx, cancel := context.WithTimeout(ctx, httpCallTimeout)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()

	c.mu.Lock()
	c.next++
	id := c.next
	c.mu.Unlock()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, errors.New("cannot encode HTTP MCP request")
	}
	res, err := c.send(ctx, http.MethodPost, body)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}

	if method == "initialize" {
		sid := res.Header.Get(sessionHeader)
		if len(sid) > 1024 || strings.ContainsAny(sid, "\r\n") {
			return nil, errors.New("invalid HTTP MCP session ID")
		}
		c.mu.Lock()
		c.session = sid
		c.mu.Unlock()
	}

	m, err := readHTTPReply(res, id)
	if err != nil {
		return nil, err
	}
	if m.Error != nil {
		return nil, m.Error
	}
	if method == "initialize" {
		var init map[string]json.RawMessage
		var version string
		if json.Unmarshal(m.Result, &init) == nil && json.Unmarshal(init["protocolVersion"], &version) == nil &&
			version != "" && len(version) <= 64 && strings.IndexFunc(version, func(r rune) bool { return r < 0x20 || r > 0x7e }) < 0 {
			c.mu.Lock()
			c.version = version
			c.mu.Unlock()
		}
	}
	return m.Result, nil
}

func (c *httpConn) notify(method string) error {
	ctx, cancel := context.WithTimeout(c.ctx, httpNotifyTimeout)
	defer cancel()
	body, err := json.Marshal(map[string]string{"jsonrpc": "2.0", "method": method})
	if err != nil {
		return errors.New("cannot encode HTTP MCP notification")
	}
	res, err := c.send(ctx, http.MethodPost, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return nil
}

func (c *httpConn) send(ctx context.Context, method string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.entry.URL, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("cannot create HTTP MCP request")
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
	}
	c.mu.Lock()
	sid, version := c.session, c.version
	c.mu.Unlock()
	req.Header.Set(versionHeader, version)
	if sid != "" {
		req.Header.Set(sessionHeader, sid)
	}
	if c.entry.Secret != "" {
		value, err := httpSecret(c.store, c.entry.Secret)
		if err != nil {
			c.cancel(err)
			return nil, err
		}
		if c.entry.SecretHeader == "" {
			req.Header.Set("Authorization", "Bearer "+value)
		} else {
			req.Header.Set(c.entry.SecretHeader, value)
		}
	}
	res, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("HTTP MCP request failed")
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		err = errors.New("HTTP 401 unauthorized")
	case res.StatusCode == http.StatusNotFound && sid != "":
		err = errors.New("HTTP 404 session expired")
	}
	if err != nil {
		c.cancel(err)
		res.Body.Close()
		return nil, err
	}
	return res, nil
}

func (c *httpConn) close() {
	defer c.client.CloseIdleConnections()
	c.mu.Lock()
	hasSession := c.session != ""
	c.mu.Unlock()
	if hasSession {
		ctx, cancel := context.WithTimeout(context.Background(), httpCloseTimeout)
		defer cancel()
		if res, err := c.send(ctx, http.MethodDelete, nil); err == nil {
			res.Body.Close()
		}
	}
}

func readHTTPReply(res *http.Response, id int64) (inbound, error) {
	media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	switch media {
	case "application/json":
		data, err := io.ReadAll(io.LimitReader(res.Body, maxLine+1))
		if err == nil && len(data) <= maxLine {
			if msg, ok := matchHTTPReply(data, id); ok {
				return msg, nil
			}
		}
	case "text/event-stream":
		return readSSEReply(res.Body, id)
	default:
		return inbound{}, errors.New("unsupported HTTP MCP reply content type")
	}
	return inbound{}, errors.New("invalid HTTP MCP JSON reply")
}

func readSSEReply(r io.Reader, id int64) (inbound, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	var data bytes.Buffer
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			if msg, ok := matchHTTPReply(data.Bytes(), id); ok {
				return msg, nil
			}
			data.Reset()
			continue
		}
		if field, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			field = bytes.TrimPrefix(field, []byte(" "))
			if data.Len()+len(field)+1 > maxLine {
				return inbound{}, errors.New("HTTP MCP SSE event is too large")
			}
			data.Write(field)
			data.WriteByte('\n')
		}
	}
	if sc.Err() == nil {
		if msg, ok := matchHTTPReply(data.Bytes(), id); ok {
			return msg, nil
		}
	}
	return inbound{}, errors.New("HTTP MCP SSE ended without a reply")
}

func matchHTTPReply(data []byte, id int64) (inbound, bool) {
	var msg inbound
	var got int64
	ok := json.Unmarshal(data, &msg) == nil && msg.Method == "" &&
		json.Unmarshal(msg.ID, &got) == nil && got == id && (msg.Error != nil || len(msg.Result) > 0)
	return msg, ok
}
