package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/internal/tsapi"
)

// rmdev deletes the dev tailnet device with this hostname, so peers stop dialing a node that is gone while the
// control plane still lists it online.
func rmdev(host string) error {
	secret, err := fx.ReadWireSecret()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	api := tsapi.Client{}
	tok, err := api.Token(ctx, secret)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tsapi.DefaultURL+"/api/v2/tailnet/-/devices", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("list devices: no answer from the Tailscale API")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("list devices: the Tailscale API answered HTTP %d", resp.StatusCode)
	}
	var out struct {
		Devices []struct{ ID, Hostname string }
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return errors.New("list devices: unreadable answer")
	}
	for _, d := range out.Devices {
		if d.Hostname == host {
			return api.DeleteDevice(ctx, tok, d.ID)
		}
	}
	return nil
}
