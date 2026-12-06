// Package zero is Protocol Zero: the fixed channel a node takes the chief's build through, whatever
// protocol versions differ. One read-only route, plain HTTP over the tailnet, no authentication.
package zero

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/release"
)

// Port is the tailnet port of the endpoint. It is fixed forever: a configurable port would be a version.
const Port = 7182

const (
	routePrefix   = "/release/"
	headerVersion = "Op-Version"
	headerSHA256  = "Op-Sha256"

	dialTimeout = 3 * time.Second
	headTimeout = 3 * time.Second
)

// Handler serves the release store of stateDir at /release/<os>-<arch>: HEAD and GET, headers
// Op-Version, Op-Sha256, Content-Length; GET adds the bytes. 404 when there is no release for the
// platform or this node is pinned to a chief; 405 for any other method; 404 for any other path.
func Handler(stateDir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "GET and HEAD only", http.StatusMethodNotAllowed)
			return
		}
		platform, ok := strings.CutPrefix(r.URL.Path, routePrefix)
		if !ok || platform == "" || strings.Contains(platform, "/") {
			http.NotFound(w, r)
			return
		}
		if _, pinned, _ := chiefpin.Pinned(stateDir); pinned {
			http.NotFound(w, r)
			return
		}
		store := release.New(stateDir)
		row, found, err := store.Find(platform)
		if err != nil {
			http.Error(w, "read the release list", http.StatusInternalServerError)
			return
		}
		if !found {
			http.NotFound(w, r)
			return
		}
		f, err := store.Open(platform)
		if err != nil {
			http.Error(w, "open the release", http.StatusInternalServerError)
			return
		}
		defer f.Close()
		h := w.Header()
		h.Set(headerVersion, row.Version)
		h.Set(headerSHA256, row.SHA256)
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Length", strconv.FormatInt(row.Size, 10))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = io.Copy(w, io.LimitReader(f, row.Size))
		}
	})
}

// Client reads the endpoint of the chief. Dial opens a connection to the chief's Port.
type Client struct {
	Dial func(ctx context.Context) (net.Conn, error)
}

func (c *Client) do(ctx context.Context, method, platform string) (*http.Response, error) {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dctx, cancel := context.WithTimeout(ctx, dialTimeout)
			defer cancel()
			return c.Dial(dctx)
		},
		DisableKeepAlives: true,
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://zero"+routePrefix+platform, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("ask the chief for the %s build: %w", platform, err)
	}
	return resp, nil
}

// Head is the chief's current build for platform, read from the headers. ok is false when it has none.
func (c *Client) Head(ctx context.Context, platform string) (row release.Row, ok bool, err error) {
	var resp *http.Response
	for i := range 2 {
		hctx, cancel := context.WithTimeout(ctx, headTimeout)
		resp, err = c.do(hctx, http.MethodHead, platform)
		cancel()
		if err == nil || ctx.Err() != nil || i == 1 {
			break
		}
	}
	if err != nil {
		return release.Row{}, false, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return release.Row{}, false, nil
	case resp.StatusCode != http.StatusOK:
		return release.Row{}, false, fmt.Errorf("the chief answered %s for the %s build", resp.Status, platform)
	}
	row = release.Row{
		Platform: platform,
		Version:  resp.Header.Get(headerVersion),
		SHA256:   resp.Header.Get(headerSHA256),
		Size:     resp.ContentLength,
	}
	if row.Version == "" || row.SHA256 == "" || row.Size < 0 {
		return release.Row{}, false, fmt.Errorf("the chief's answer for the %s build lacks %s, %s or Content-Length", platform, headerVersion, headerSHA256)
	}
	return row, true, nil
}

// Open is the body of the chief's build for platform. A status other than 200 is an error.
func (c *Client) Open(ctx context.Context, platform string) (io.ReadCloser, error) {
	resp, err := c.do(ctx, http.MethodGet, platform)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("the chief answered %s for the %s build", resp.Status, platform)
	}
	return resp.Body, nil
}
