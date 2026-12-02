package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mcp"
	opnode "barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/transport"
)

// hold stands in for what `op project launch` does into a container: it gives the node the project credential read
// from stdin and the node's own endpoint as node1, so `op mcp bridge` on this node reaches this node's MCPs. It
// talks to a running node and never prints the credential.
func hold(args []string) error {
	fs := flag.NewFlagSet("hold", flag.ExitOnError)
	home := fs.String("home", "", "the node's HOME")
	_ = fs.Parse(args)
	if *home == "" {
		return fmt.Errorf("hold needs --home")
	}
	b, err := os.ReadFile(filepath.Join(*home, ".optest", "credential"))
	if err != nil {
		return err
	}
	in, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	cred := strings.TrimSpace(string(in))
	if err := os.Setenv("HOME", *home); err != nil {
		return err
	}
	tr, err := transport.NewFactory(transport.Options{
		Dial: opnode.Dial,
	})(hosts.Host{Name: hosts.Local, Kind: hosts.KindLocal})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := client.ConnectHello(ctx, tr, "", protocol.Hello{Credential: strings.TrimSpace(string(b))})
	if err != nil {
		return err
	}
	defer c.Close()
	var ep mcp.EndpointResult
	if err := c.Call(ctx, "mcp.endpoint", struct{}{}, &ep); err != nil {
		return err
	}
	var res mcp.HoldResult
	if err := c.Call(ctx, "mcp.hold", mcp.HoldParams{Node1: ep, Credential: cred}, &res); err != nil {
		return err
	}
	if !res.Held {
		return fmt.Errorf("the node did not hold the credential")
	}
	return nil
}
