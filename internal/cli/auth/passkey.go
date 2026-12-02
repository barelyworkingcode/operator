package auth

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"context"
	"net/url"
)

func passkeySub(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "passkey",
		Summary: "print a one-time link that adds a passkey on another device; a chief waits for the owner's Allow",
		Usage:   "op owner passkey [--base <url>] [--json]",
		Flags:   []base.Flag{{Name: "--base", Value: "url", Summary: "the address the device uses, such as http://localhost:7181; the default is the node's tailnet name"}},
		Handler: passkeyAdd(deps),
	}
}

func recoverySub(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "recovery",
		Summary: "make a new recovery code; the old one stops working; a chief waits for the owner's Allow",
		Usage:   "op owner recovery --new [--json]",
		Flags:   []base.Flag{{Name: "--new", Summary: "print a new recovery code, once, and end the old one"}},
		Handler: passkeyRecovery(deps),
	}
}

func passkeyRecovery(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if _, ok := c.Flags["--new"]; !ok {
			return base.Result{}, base.Usage("run: op owner recovery --new", "say --new to make a new recovery code")
		}
		conn, err := link.ConnectLocal(context.Background(), deps, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		defer conn.Close()
		var out struct {
			RecoveryCode string `json:"recovery_code"`
		}
		if err := link.AskedCall(conn, "passkey.recovery", struct{}{}, &out); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: recoveryText(out.RecoveryCode), Data: out}, nil
	}
}

type deviceLink struct {
	URL       string `json:"url"`
	ExpiresAt string `json:"expires_at"`
	RPID      string `json:"rp_id"`
}

func passkeyAdd(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		conn, err := link.ConnectLocal(context.Background(), deps, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		defer conn.Close()
		var out deviceLink
		params := map[string]string{"base": c.Flags["--base"]}
		if err := link.AskedCall(conn, "passkey.add", params, &out); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: deviceLinkText(out), Data: out}, nil
	}
}

// deviceLinkText is the link, then what to know before using it. A host that is not localhost is a tailnet name.
func deviceLinkText(l deviceLink) string {
	text := l.URL + "\nValid for 10 minutes, one use.\n"
	if u, err := url.Parse(l.URL); err == nil && u.Scheme == "https" && u.Hostname() != "localhost" {
		text += "The passkey works only on this host name.\n"
	}
	return text
}
