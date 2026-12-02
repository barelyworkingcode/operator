package cloudhv

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// apiClient speaks the VMM's REST API on its Unix socket (--api-socket).
type apiClient struct{ sock string }

const apiWait = 5 * time.Second

func (a apiClient) do(ctx context.Context, method, endpoint string) error {
	ctx, cancel := context.WithTimeout(ctx, apiWait)
	defer cancel()
	c := http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", a.sock)
		},
		DisableKeepAlives: true,
	}}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost/api/v1/"+endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		first, _, _ := strings.Cut(strings.TrimSpace(string(body)), "\n")
		return fmt.Errorf("%s %s: %s %s", method, endpoint, resp.Status, first)
	}
	return nil
}

func (a apiClient) ping(ctx context.Context) error { return a.do(ctx, http.MethodGet, "vmm.ping") }

func (a apiClient) put(ctx context.Context, endpoint string) error {
	return a.do(ctx, http.MethodPut, endpoint)
}
