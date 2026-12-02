package setup

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/nodemesh"
	"barelyworkingcode/operator/internal/cli/vault"

	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/term"
	"barelyworkingcode/operator/internal/tsapi"
)

const (
	joinTag       = vault.JoinTag
	chiefTag      = vault.ChiefTag
	policyLink    = "https://login.tailscale.com/admin/acls/file"
	oauthLink     = "https://login.tailscale.com/admin/settings/oauth"
	policySnippet = `"tagOwners": {"tag:op": ["autogroup:admin", "tag:op", "tag:op-chief"], "tag:op-chief": ["autogroup:admin", "tag:op-chief"], "tag:op-worker": ["autogroup:admin", "tag:op"]}, "acls": [{"action": "accept", "src": ["autogroup:admin", "tag:op-chief", "tag:op"], "dst": ["autogroup:admin:*", "tag:op-chief:*", "tag:op:*", "tag:op-worker:*"]}, {"action": "accept", "src": ["tag:op-worker"], "dst": ["tag:op-chief:*", "tag:op:*", "tag:op-worker:*", "autogroup:admin:7180"]}]`
	tokenStep     = "request an access token" // tsapi.Error.Step of the OAuth token request
)

var chiefTags = []string{vault.JoinTag, vault.ChiefTag}

type setupStep struct {
	Step   string `json:"step"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}

type setupDoc struct {
	Steps  []setupStep `json:"steps"`
	Name   string      `json:"name"`
	Device string      `json:"device"`
}

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "setup",
		Summary: "set up the tailnet once: policy tags, OAuth clients, a key join, and a checked join key",
		Usage:   "op setup [--name <name>] [--control-url <url>] [--api-url <url>] [--owner-login <login>] [--json]",
		Flags: []base.Flag{
			{Name: "--name", Value: "name", Summary: "the node's name; its device is op-<name>; default this machine's short host name"},
			{Name: "--control-url", Value: "url", Summary: "a self-hosted control server, such as headscale; default Tailscale's"},
			{Name: "--api-url", Value: "url", Summary: "the API that mints join keys; default " + tsapi.DefaultURL},
			{Name: "--owner-login", Value: "login", Summary: "the login the page sign-in accepts as the owner; default none"},
		},
		Handler: handler(deps),
	}
}

func handler(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if _, set := c.Flags["--api-url"]; set {
			if err := validAPIURL(c.Flags["--api-url"]); err != nil {
				return base.Result{}, base.Usage("pass --api-url <url>, such as https://api.tailscale.com; use https unless the host is this machine", "%v", err)
			}
		}
		if name, named := c.Flags["--name"]; named {
			if err := mesh.ValidName(name); err != nil {
				return base.Result{}, base.Usage("pass --name <name>, using a-z, 0-9 and -", "%v", err)
			}
		}
		if err := mesh.ValidControlURL(c.Flags["--control-url"]); err != nil {
			return base.Result{}, base.Usage("pass --control-url <url>, such as https://headscale.example.com", "%v", err)
		}
		ownerLogin, ownerSet := c.Flags["--owner-login"]
		if ownerSet {
			if err := validOwnerLogin(ownerLogin); err != nil {
				return base.Result{}, base.Usage("pass --owner-login <login>, such as you@example.com", "%v", err)
			}
		}
		cfg, joinedBefore, err := mesh.LoadConfig(deps.StateDir)
		if err != nil {
			return base.Result{}, base.Failed("fix "+deps.StateDir+"/mesh.json, then run: op setup", "%v", err)
		}
		if joinedBefore && ownerSet && ownerLogin != cfg.OwnerLogin {
			return base.Result{}, base.Usage("leave out --owner-login, or remove "+deps.StateDir+"/mesh.json and "+deps.StateDir+"/node/tailnet by hand to join again",
				"this node joined with owner_login %q; --owner-login %q would change it, and leave is not in op yet", cfg.OwnerLogin, ownerLogin)
		}
		apiURL := cfg.APIURL
		if url, set := c.Flags["--api-url"]; set {
			apiURL = url
		}

		if err := link.AllowSensitive(deps, c, "op setup"); err != nil {
			return base.Result{}, err
		}

		doc := setupDoc{Steps: []setupStep{}}
		say := func(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...) }

		say("1. In the Tailscale admin console, add these tags to the tailnet policy file.")
		doc.Steps = append(doc.Steps, printPolicySnippet(say))
		say("   ok: step 3 and step 4 check that Tailscale accepts the tags")

		say("2. Make two Tailscale OAuth clients and give op their secrets.")
		var stdin *bufio.Reader
		clients := []struct {
			step   string
			secret string
			scopes string
			tag    string
		}{
			{"oauth", vault.OAuthSecret, "the scopes auth_keys and devices:core (both write)", joinTag},
			{"oauth-chief", vault.ChiefOAuthSecret, "the scope auth_keys (write)", chiefTag},
		}
		for _, cl := range clients {
			stored, err := vault.SecretStored(deps, cl.secret)
			if err != nil {
				return base.Result{}, err
			}
			if stored {
				doc.Steps = append(doc.Steps, setupStep{Step: cl.step, State: "done", Detail: "secret " + cl.secret + " is stored; replace it with: op secret add " + cl.secret + " --replace"})
				say("   done: secret %s is stored", cl.secret)
				continue
			}
			say("   Open %s and make a client with %s", oauthLink, cl.scopes)
			say("   and the tag %s. Then give op its secret.", cl.tag)
			value, err := readStepSecret(deps, &stdin, cl.secret)
			if err != nil {
				return base.Result{}, err
			}
			if err := deps.Secrets.Put(cl.secret, value); err != nil {
				return base.Result{}, vault.SecretFailure(err)
			}
			doc.Steps = append(doc.Steps, setupStep{Step: cl.step, State: "ok", Detail: "secret " + cl.secret + " is stored"})
			say("   ok: secret %s is stored", cl.secret)
		}

		say("3. Join this machine to your tailnet.")
		var join mesh.JoinResult
		if joinedBefore {
			if !slices.Contains(cfg.Tags, chiefTag) {
				return base.Result{}, base.Failed("run: op node leave, then op setup",
					"step 3 (join): this node joined without %s", chiefTag)
			}
			res, err := nodemesh.Join(deps)(base.Call{Flags: c.Flags, Trace: c.Trace})
			if err != nil {
				return base.Result{}, err
			}
			join = res.Data.(mesh.JoinResult)
		} else if join, err = keyJoin(deps, c, apiURL, ownerLogin); err != nil {
			return base.Result{}, err
		}
		doc.Name, doc.Device = join.Name, join.Device
		state := "ok"
		if !join.Joined {
			state = "done"
		}
		doc.Steps = append(doc.Steps, setupStep{Step: "join", State: state, Detail: "joined as " + join.Device})
		say("   %s: %s", state, doc.Steps[len(doc.Steps)-1].Detail)

		apiURL, err = saveAPIURL(deps, c.Flags)
		if err != nil {
			return base.Result{}, err
		}

		say("4. Mint a key for %s and join a throwaway node with it.", joinTag)
		checked, err := checkKey(deps, c.Trace, apiURL)
		if err != nil {
			return base.Result{}, err
		}
		doc.Steps = append(doc.Steps, setupStep{Step: "check", State: "ok", Detail: checked.Device + " joined as " + joinTag + " and was removed"})
		say("   ok: %s", doc.Steps[len(doc.Steps)-1].Detail)

		return base.Result{Text: fmt.Sprintf("setup is complete: %s is on the tailnet and can mint join keys\n", doc.Device), Data: doc}, nil
	}
}

// validOwnerLogin takes 1 to 254 printable characters and no space.
func validOwnerLogin(login string) error {
	if n := utf8.RuneCountInString(login); n < 1 || n > 254 {
		return fmt.Errorf("--owner-login must be 1 to 254 characters, not %d", n)
	}
	for _, r := range login {
		if !unicode.IsPrint(r) || unicode.IsSpace(r) {
			return errors.New("--owner-login must hold printable characters and no space")
		}
	}
	return nil
}

// readStepSecret reads one secret for setup: from the hidden prompt on a terminal, or one line from stdin.
func readStepSecret(deps base.Deps, stdin **bufio.Reader, name string) (string, error) {
	if f, ok := deps.Stdin.(*os.File); ok && term.IsTerminal(f) {
		return vault.ReadSecretValue(deps, name)
	}
	if deps.Stdin == nil {
		return "", base.Usage("pipe the value on stdin", "no value on stdin")
	}
	if *stdin == nil {
		*stdin = bufio.NewReader(deps.Stdin)
	}
	line, err := readBoundedLine(*stdin, 64<<10+4)
	if err != nil {
		return "", base.Failed("pipe the value on stdin", "cannot read stdin: %v", err)
	}
	d := deps
	d.Stdin = strings.NewReader(line)
	return vault.ReadSecretValue(d, name)
}

func readBoundedLine(r *bufio.Reader, limit int) (string, error) {
	var buf []byte
	for len(buf) < limit {
		chunk, err := r.ReadSlice('\n')
		if remain := limit - len(buf); len(chunk) > remain {
			buf = append(buf, chunk[:remain]...)
			return string(buf), nil
		}
		buf = append(buf, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return string(buf), nil
	}
	return string(buf), nil
}

// keyJoin joins a Mac that has not joined, with a key minted in this process. The
// OAuth secret goes no further than the token request; the key goes to the node in mesh.join on the
// local socket only, and every message here is cut of it.
func keyJoin(deps base.Deps, c base.Call, apiURL, ownerLogin string) (mesh.JoinResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), vault.SetupTimeout)
	defer cancel()
	if apiURL == "" {
		apiURL = tsapi.DefaultURL
	}
	key, err := vault.MintKey(ctx, deps, apiURL, vault.ChiefOAuthSecret, chiefTags, false)
	if err != nil {
		return mesh.JoinResult{}, mintFailure(err, "step 3 (join)", vault.ChiefOAuthSecret, chiefTags)
	}
	conn, err := link.ConnectLocal(ctx, deps, c.Trace)
	if err != nil {
		return mesh.JoinResult{}, err
	}
	defer conn.Close()
	params := mesh.JoinParams{
		Name: c.Flags["--name"], ControlURL: c.Flags["--control-url"], Key: key,
		Tags: chiefTags, OwnerLogin: ownerLogin,
	}
	var res mesh.JoinResult
	err = conn.Stream(ctx, "mesh.join", params, func(json.RawMessage) error { return nil }, &res)
	if err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) {
			err = errors.New(perr.Message)
		}
		return mesh.JoinResult{}, base.Failed("check that this machine reaches the control server, then run: op setup",
			"step 3 (join): the node did not join with the key: %s", strings.ReplaceAll(err.Error(), key, "[key]"))
	}
	return res, nil
}

// saveAPIURL keeps the API URL in mesh.json: the flag when given, else what is saved.
func saveAPIURL(deps base.Deps, flags map[string]string) (string, error) {
	cfg, ok, err := mesh.LoadConfig(deps.StateDir)
	if err != nil {
		return "", base.Failed("fix "+deps.StateDir+"/mesh.json, then run: op setup", "%v", err)
	}
	if !ok {
		return "", base.Failed("run: op setup", "the node joined but %s/mesh.json is missing", deps.StateDir)
	}
	if url, set := flags["--api-url"]; set && url != cfg.APIURL {
		cfg.APIURL = url
		if err := mesh.SaveConfig(deps.StateDir, cfg); err != nil {
			return "", base.Failed("check the permissions of "+deps.StateDir, "%v", err)
		}
	}
	return cfg.APIURL, nil
}

// checkKey mints in this process: the OAuth secret goes no further than the token request, and the
// key goes to the node in mesh.check only.
func checkKey(deps base.Deps, trace, apiURL string) (mesh.CheckResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), vault.SetupTimeout)
	defer cancel()
	key, err := vault.MintHostKey(ctx, deps, apiURL, joinTag, true)
	if err != nil {
		return mesh.CheckResult{}, mintFailure(err, "step 4 (check)", vault.OAuthSecret, []string{joinTag})
	}
	conn, err := link.ConnectLocal(ctx, deps, trace)
	if err != nil {
		return mesh.CheckResult{}, err
	}
	defer conn.Close()
	var out mesh.CheckResult
	if err := conn.Call(ctx, "mesh.check", mesh.CheckParams{Key: key, Tags: []string{joinTag}}, &out); err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) {
			return mesh.CheckResult{}, base.Failed("step 1 (policy): "+joinTag+" must be in the policy and on the OAuth client; then run: op setup",
				"step 4 (check): the throwaway node did not join as %s: %s", joinTag, perr.Message)
		}
		return mesh.CheckResult{}, link.NodeCallError("local", err)
	}
	if !out.Removed {
		return mesh.CheckResult{}, base.Failed("remove the device "+out.Device+" in the admin console, then run: op setup",
			"step 4 (check): the throwaway node %s joined but could not log out", out.Device)
	}
	return out, nil
}

// mintFailure maps an error of vault.MintKey to the setup step that failed. step names the failure
// that is neither the OAuth token nor a key the API refused.
func mintFailure(err error, step, secretName string, tags []string) error {
	var ce *base.Error
	if errors.As(err, &ce) {
		return err
	}
	var ae *tsapi.Error
	switch {
	case errors.As(err, &ae) && ae.Step == tokenStep:
		return apiFailure(err, "step 2 (oauth)",
			"check the client secret, or run: op secret add "+secretName+" --replace, then run: op setup")
	case errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500:
		return base.Failed("step 1 (policy): add "+policySnippet+" at "+policyLink+", give the OAuth client the scope auth_keys and the tag, then run: op setup",
			"Tailscale refused to mint a key for %s (HTTP %d): check the policy (step 1) or the OAuth client's scopes (step 2)", strings.Join(tags, ", "), ae.Status)
	}
	return apiFailure(err, step, "check that the API answers, then run: op setup")
}

func apiFailure(err error, step, hint string) *base.Error {
	return base.Failed(hint, "%s: %v", step, err)
}

// validAPIURL refuses a plain-http API outside this machine and its private networks: the token request carries the OAuth secret.
func validAPIURL(raw string) error {
	if err := mesh.ValidControlURL(raw); err != nil {
		return err
	}
	u, _ := url.Parse(raw)
	if u.Scheme == "http" {
		if ip, err := netip.ParseAddr(u.Hostname()); (err != nil || !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast())) && u.Hostname() != "localhost" {
			return fmt.Errorf("%q would send the OAuth secret in clear", raw)
		}
	}
	return nil
}

// printPolicySnippet tells the owner which entries to paste; op never reads or writes the policy.
func printPolicySnippet(say func(string, ...any)) setupStep {
	say("   Open %s and add to it:", policyLink)
	say("   %s", policySnippet)
	return setupStep{Step: "policy", State: "ok", Detail: "tags " + joinTag + ", " + chiefTag + " and " + vault.WorkerTag + " are in the policy snippet"}
}
