package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/internal/tsapi"
)

func readChiefSecret() (string, error) {
	path := os.Getenv("OPTEST_WIRE_CHIEF_SECRET_FILE")
	if path == "" {
		if value, ok := os.LookupEnv("OPTEST_WIRE_CHIEF_SECRET"); ok {
			return strings.TrimSpace(value), nil
		}
		path = filepath.Join(fx.Root(), "wire", "chief-secret")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("no dev tailnet chief credential; run with --net tailscale and bind TS_DEV_CHIEF_KEY")
	}
	return strings.TrimSpace(string(b)), nil
}

// mintKey makes one ephemeral, pre-authorised join key on the dev tailnet.
func mintKey(chief bool) (string, error) {
	var (
		secret string
		err    error
		tag    = "tag:op"
	)
	if chief {
		tag = "tag:op-chief"
		secret, err = readChiefSecret()
	} else {
		secret, err = fx.ReadWireSecret()
	}
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	api := tsapi.Client{}
	tok, err := api.Token(ctx, secret)
	if err != nil {
		return "", err
	}
	return api.CreateKey(ctx, tok, tsapi.KeyRequest{Tags: []string{tag}, Ephemeral: true})
}

// key prints one join key on stdout, for a test to pipe into op node join --key-stdin.
func key() error {
	k, err := mintKey(false)
	if err != nil {
		return err
	}
	fmt.Println(k)
	return nil
}
