package main

import (
	"context"
	"fmt"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/internal/tsapi"
)

// mintKey makes one ephemeral, pre-authorised join key on the dev tailnet.
func mintKey(chief bool) (string, error) {
	var (
		secret string
		err    error
		tag    = "tag:op"
	)
	if chief {
		tag = "tag:op-chief"
		secret, err = fx.ReadWireChiefSecret(fx.Root())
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

// key prints one join key on stdout, for a test to pipe into op node join --key-stdin. With chief its tag is tag:op-chief.
func key(chief bool) error {
	k, err := mintKey(chief)
	if err != nil {
		return err
	}
	fmt.Println(k)
	return nil
}
