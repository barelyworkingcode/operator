package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/tsapi"
)

// devTailnet is the guarded way to the dev tailnet: the OAuth secret, an access token, and the API.
// Nothing here prints the secret or the token.
type devTailnet struct {
	secret, token string
	api           tsapi.Client
}

// guardDevTailnet checks that the credentials reach the expected tailnet before any node starts.
func guardDevTailnet(ctx context.Context, fallbackID ...string) (*devTailnet, error) {
	const bindings = "bind the project values with op project set <p> --secret <name>=env:TS_DEV_KEY, --secret <name>=env:TS_DEV_CLIENT_ID, and op project set <p> --secret <name>=env:TS_DEV_TAILNET"
	if os.Getenv("TS_DEV_CLIENT_ID") == "" || os.Getenv("TS_DEV_KEY") == "" {
		return nil, fmt.Errorf("--net tailscale needs TS_DEV_CLIENT_ID and TS_DEV_KEY; %s", bindings)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(home, ".config", "op", "dev-tailnet"))
	var want string
	if err == nil {
		if want, err = parseTailnetMarker(string(b)); err != nil {
			return nil, err
		}
	}
	if len(fallbackID) != 0 && os.IsNotExist(err) {
		want = strings.TrimSpace(fallbackID[0])
		if want == "" || want == "-" {
			return nil, fmt.Errorf("--net tailscale needs an explicit TS_DEV_TAILNET id or ~/.config/op/dev-tailnet; %s", bindings)
		}
	} else if err != nil {
		return nil, fmt.Errorf("--net tailscale needs the marker ~/.config/op/dev-tailnet: %w", err)
	}
	d := &devTailnet{secret: os.Getenv("TS_DEV_KEY")}
	if d.token, err = d.api.Token(ctx, d.secret); err != nil {
		return nil, fmt.Errorf("dev tailnet credentials: %w", err)
	}
	if _, err := d.devices(ctx, want); err != nil {
		return nil, fmt.Errorf("the credentials do not reach the expected dev tailnet: %w", err)
	}
	return d, nil
}

// parseTailnetMarker takes the tailnet_id from the marker's key=value lines and ignores the others.
func parseTailnetMarker(text string) (string, error) {
	for _, line := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && strings.TrimSpace(k) == "tailnet_id" {
			if v = strings.TrimSpace(v); v != "" {
				return v, nil
			}
		}
	}
	return "", errors.New("~/.config/op/dev-tailnet has no tailnet_id= line")
}

type device struct{ ID, Name, Hostname string }

// devices lists the devices of a tailnet: "-" is the credentials' own.
func (d *devTailnet) devices(ctx context.Context, tailnet string) ([]device, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tsapi.DefaultURL+"/api/v2/tailnet/"+url.PathEscape(tailnet)+"/devices", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errors.New("list devices: no answer from the Tailscale API")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("list devices: the Tailscale API answered HTTP %d", resp.StatusCode)
	}
	var out struct{ Devices []device }
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return nil, errors.New("list devices: unreadable answer")
	}
	return out.Devices, nil
}

// sweepDevices deletes every device the run made (names op-optest-<run>-*), then lists until none remain,
// for up to a minute, and prints `devices left: N`. It uses its own context: a cancelled run still cleans up.
func (d *devTailnet) sweepDevices(run string) (left int, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	tok, err := d.api.Token(ctx, d.secret)
	if err != nil {
		return 0, err
	}
	d.token = tok
	prefix := "op-optest-" + run + "-"
	end := time.Now().Add(time.Minute)
	for {
		devs, err := d.devices(ctx, "-")
		if err != nil {
			return 0, err
		}
		var mine []device
		for _, v := range devs {
			if strings.HasPrefix(v.Hostname, prefix) || strings.HasPrefix(v.Name, prefix) {
				mine = append(mine, v)
			}
		}
		left = len(mine)
		if left == 0 || time.Now().After(end) {
			fmt.Printf("devices left: %d\n", left)
			return left, nil
		}
		for _, v := range mine {
			if err := d.api.DeleteDevice(ctx, d.token, v.ID); err != nil {
				fmt.Fprintln(os.Stderr, "optest: delete a device:", err)
			}
		}
		time.Sleep(2 * time.Second)
	}
}
