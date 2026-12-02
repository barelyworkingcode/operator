package vault

import (
	"barelyworkingcode/operator/internal/cli/base"

	"context"
	"errors"
	"net/http"
	"time"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/tsapi"
)

const (
	JoinTag          = "tag:op"           // a host node's tag
	ChiefTag         = protocol.TagChief  // the chief node's tag
	WorkerTag        = protocol.TagWorker // a worker container's tag: receivers cap it at worker
	OAuthSecret      = "tailscale-oauth"
	ChiefOAuthSecret = "tailscale-oauth-chief"
	SetupTimeout     = 2 * time.Minute
)

// MintKey reads secretName from the store and asks Tailscale for one key carrying tags. Errors name the
// step and the HTTP status only.
func MintKey(ctx context.Context, deps base.Deps, apiURL, secretName string, tags []string, ephemeral bool) (string, error) {
	value, err := deps.Secrets.Get(secretName)
	if err != nil {
		return "", SecretFailure(err)
	}
	api := tsapi.Client{BaseURL: apiURL}
	token, err := api.Token(ctx, value)
	if err != nil {
		return "", err
	}
	return api.CreateKey(ctx, token, tsapi.KeyRequest{Tags: tags, Ephemeral: ephemeral})
}

// MintHostKey reads the host OAuth secret and asks Tailscale for one key with one tag.
func MintHostKey(ctx context.Context, deps base.Deps, apiURL, tag string, ephemeral bool) (string, error) {
	return MintKey(ctx, deps, apiURL, OAuthSecret, []string{tag}, ephemeral)
}

// WorkerJoinKey mints a single-use, pre-authorised, ephemeral key tagged for a worker.
func WorkerJoinKey(ctx context.Context, deps base.Deps) (key string, ok bool, err error) {
	cfg, ok, err := mesh.LoadConfig(deps.StateDir)
	if err != nil || !ok {
		return "", false, err
	}
	stored, err := SecretStored(deps, OAuthSecret)
	if err != nil || !stored {
		return "", false, err
	}
	key, err = MintHostKey(ctx, deps, cfg.APIURL, WorkerTag, true)
	return key, err == nil, err
}

// HostDeleteDevice asks Tailscale to delete the host's device. A device that is already gone counts as deleted.
func HostDeleteDevice(ctx context.Context, deps base.Deps, host, deviceID string) error {
	cfg, ok, err := mesh.LoadConfig(deps.StateDir)
	if err != nil {
		return base.Failed("fix "+deps.StateDir+"/mesh.json, then run the command again", "%v", err)
	}
	if !ok {
		return base.Failed("run: op setup", "host %q has a tailnet device (id %s) and this machine has no %s/mesh.json to reach the API; nothing was removed",
			host, deviceID, deps.StateDir)
	}
	value, err := deps.Secrets.Get(OAuthSecret)
	if err != nil {
		return SecretFailure(err)
	}
	ctx, cancel := context.WithTimeout(ctx, SetupTimeout)
	defer cancel()
	api := tsapi.Client{BaseURL: cfg.APIURL}
	token, err := api.Token(ctx, value)
	if err == nil {
		err = api.DeleteDevice(ctx, token, deviceID)
	}
	var ae *tsapi.Error
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return nil
	}
	if err != nil {
		return base.Failed("run: op setup to check the OAuth client, or delete the device in the admin console and remove device_id of host "+host+" from "+hosts.Path(deps.StateDir),
			"cannot delete the tailnet device of host %q (id %s): %v; nothing was removed", host, deviceID, err)
	}
	return nil
}

func DeleteOwnDevice(ctx context.Context, deps base.Deps, apiURL, deviceID string) error {
	value, err := deps.Secrets.Get(OAuthSecret)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, SetupTimeout)
	defer cancel()
	api := tsapi.Client{BaseURL: apiURL}
	token, err := api.Token(ctx, value)
	if err == nil {
		err = api.DeleteDevice(ctx, token, deviceID)
	}
	var ae *tsapi.Error
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return nil
	}
	return err
}
