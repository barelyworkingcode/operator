// Package tsapi mints join keys through Tailscale's API. It uses the standard library only.
// No error text holds a secret, a key or a response body: each names the step and the HTTP status.
package tsapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultURL is Tailscale's API.
	DefaultURL = "https://api.tailscale.com"
	// KeyLifetime is how long a minted key can join a node.
	KeyLifetime = 600 * time.Second

	clientPrefix  = "tskey-client-"
	maxResponse   = 1 << 20
	defaultClient = 30 * time.Second
)

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

type KeyRequest struct {
	Tags      []string
	Ephemeral bool
}

// Error is a failed call. Status is 0 when no response came.
type Error struct {
	Step   string
	Status int
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return fmt.Sprintf("%s: no answer from the Tailscale API", e.Step)
	}
	return fmt.Sprintf("%s: the Tailscale API answered HTTP %d", e.Step, e.Status)
}

// Token trades the OAuth client secret for a short-lived access token. Tailscale reads the client's
// id from the secret (tskey-client-<id>-<secret>), so the secret is the client_secret and the id is
// cut from it for client_id. The form body carries both; nothing goes in the URL or a header.
func (c Client) Token(ctx context.Context, secret string) (string, error) {
	form := url.Values{"grant_type": {"client_credentials"}, "client_secret": {secret}}
	if id := clientID(secret); id != "" {
		form.Set("client_id", id)
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := c.do(ctx, "request an access token", http.MethodPost, "/api/v2/oauth/token", "",
		"application/x-www-form-urlencoded", strings.NewReader(form.Encode()), &out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", errors.New("request an access token: the Tailscale API answered without a token")
	}
	return out.AccessToken, nil
}

// CreateKey mints one single-use, pre-authorised key for the tags. The key is the return value only.
func (c Client) CreateKey(ctx context.Context, token string, r KeyRequest) (string, error) {
	type create struct {
		Reusable      bool     `json:"reusable"`
		Ephemeral     bool     `json:"ephemeral"`
		Preauthorized bool     `json:"preauthorized"`
		Tags          []string `json:"tags"`
	}
	var body struct {
		Capabilities struct {
			Devices struct {
				Create create `json:"create"`
			} `json:"devices"`
		} `json:"capabilities"`
		ExpirySeconds int `json:"expirySeconds"`
	}
	body.Capabilities.Devices.Create = create{Ephemeral: r.Ephemeral, Preauthorized: true, Tags: r.Tags}
	body.ExpirySeconds = int(KeyLifetime / time.Second)
	b, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("create a join key: encode the request: %w", err)
	}
	var out struct {
		Key string `json:"key"`
	}
	if err := c.do(ctx, "create a join key", http.MethodPost, "/api/v2/tailnet/-/keys", token,
		"application/json", bytes.NewReader(b), &out); err != nil {
		return "", err
	}
	if out.Key == "" {
		return "", errors.New("create a join key: the Tailscale API answered without a key")
	}
	return out.Key, nil
}

func (c Client) DeleteDevice(ctx context.Context, token, id string) error {
	return c.do(ctx, "delete a device", http.MethodDelete, "/api/v2/device/"+url.PathEscape(id), token, "", nil, nil)
}

func (c Client) do(ctx context.Context, step, method, path, token, contentType string, body io.Reader, out any) error {
	resp, err := c.send(ctx, step, method, path, token, contentType, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &Error{Step: step, Status: resp.StatusCode}
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponse)).Decode(out); err != nil {
		return &Error{Step: step, Status: resp.StatusCode}
	}
	return nil
}

// send makes one request and returns the response whatever its status. It follows no redirect: the
// token request carries the OAuth secret. A failure to send is an *Error with Status 0.
func (c Client) send(ctx context.Context, step, method, path, token, contentType string, body io.Reader) (*http.Response, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultURL
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return nil, &Error{Step: step}
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: defaultClient}
	}
	noRedirect := *hc
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		return nil, &Error{Step: step}
	}
	return resp, nil
}

func clientID(secret string) string {
	rest, ok := strings.CutPrefix(secret, clientPrefix)
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, "-")
	return id
}
