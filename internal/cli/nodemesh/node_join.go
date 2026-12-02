package nodemesh

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/protocol"
)

func JoinVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "join",
		Summary: "join this machine's node to the tailnet, starting the node if needed",
		Usage:   "op node join [--key-stdin] [--name <name>] [--control-url <url>] [--loop <dir> [--tag <tag>]] [--json]",
		Flags: []base.Flag{
			{Name: "--key-stdin", Summary: "read a tailnet auth key, one line, from stdin instead of waiting for a login link; the key is never an argument"},
			{Name: "--name", Value: "name", Summary: "the node's name; its device is op-<name>; default this machine's short host name"},
			{Name: "--control-url", Value: "url", Summary: "a self-hosted control server, such as headscale; default Tailscale's"},
			{Name: "--loop", Value: "dir", Summary: "join the localhost network whose registry is this absolute folder, with no tailnet, key or login; for several nodes on one machine"},
			{Name: "--tag", Value: "tag", Summary: "with --loop: the tag this node states on the loop network, such as tag:op-chief or tag:op-worker; a tailnet node's tags come from its key"},
		},
		Handler: Join(deps),
	}
}

func Join(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		params := mesh.JoinParams{Name: c.Flags["--name"], ControlURL: c.Flags["--control-url"]}
		if _, named := c.Flags["--name"]; named {
			if err := mesh.ValidName(params.Name); err != nil {
				return base.Result{}, base.Usage("pass --name <name>, using a-z, 0-9 and -", "%v", err)
			}
		}
		if dir, loop := c.Flags["--loop"]; loop {
			if _, keyed := c.Flags["--key-stdin"]; keyed || params.ControlURL != "" {
				return base.Result{}, base.Usage("use --loop alone, with --name if you like", "--loop does not go with --key-stdin or --control-url")
			}
			params.LoopDir = dir
		}
		if tag, tagged := c.Flags["--tag"]; tagged {
			if params.LoopDir == "" {
				return base.Result{}, base.Usage("add --loop <dir>, or drop --tag", "--tag goes with --loop; a tailnet node's tags come from its key")
			}
			if !strings.HasPrefix(tag, "tag:") || len(tag) == len("tag:") {
				return base.Result{}, base.Usage("pass --tag tag:<name>, such as tag:op-worker", "--tag %q does not start with tag:", tag)
			}
			params.Tags = []string{tag}
		}
		if err := mesh.ValidControlURL(params.ControlURL); err != nil {
			return base.Result{}, base.Usage("pass --control-url <url>, such as https://headscale.example.com", "%v", err)
		}
		if _, fromStdin := c.Flags["--key-stdin"]; fromStdin {
			key, err := readJoinKey(deps.Stdin)
			if err != nil {
				return base.Result{}, err
			}
			params.Key = key
		}
		ctx := context.Background()
		conn, err := link.ConnectLocal(ctx, deps, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		defer conn.Close()
		if params.Key == "" && params.LoopDir == "" {
			if _, joined, _ := mesh.LoadConfig(deps.StateDir); !joined {
				fmt.Fprintln(os.Stderr, "waiting for a login link; the node joins as the person who opens it, not as a tagged device")
			}
		}
		var res mesh.JoinResult
		err = conn.Stream(ctx, "mesh.join", params, printJoinLink, &res)
		if errors.Is(err, client.ErrStreamEnded) {
			return base.Result{}, base.Failed("run: op node down, then op node join", "the node ended the join before it finished")
		}
		var perr *protocol.Error
		if errors.As(err, &perr) {
			cut := *perr
			cut.Message = cutKey(cut.Message, params.Key)
			return base.Result{}, link.NodeCallError(hosts.Local, &cut)
		}
		if err != nil {
			return base.Result{}, base.Failed("run: op node join", "%v", cutKey(err.Error(), params.Key))
		}
		return base.Result{Text: joinText(res), Data: res}, nil
	}
}

func cutKey(msg, key string) string {
	if key == "" {
		return msg
	}
	return strings.ReplaceAll(msg, key, "[key]")
}

// readJoinKey takes the first line of stdin. The key goes no further than the node's join request.
func readJoinKey(in io.Reader) (string, error) {
	line, err := bufio.NewReader(io.LimitReader(in, 4096)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", base.Failed("pipe the key to stdin", "read the key from stdin: %v", err)
	}
	key := strings.TrimSpace(line)
	if key == "" {
		return "", base.Usage("pipe the key to stdin, such as: printf '%s\\n' \"$KEY\" | op node join --key-stdin", "--key-stdin read an empty line")
	}
	return key, nil
}

func printJoinLink(raw json.RawMessage) error {
	var ev mesh.JoinEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return fmt.Errorf("decode the login link: %w", err)
	}
	if ev.AuthURL != "" {
		fmt.Fprintf(os.Stderr, "open this link to join the tailnet: %s\n", ev.AuthURL)
	}
	return nil
}

func joinText(res mesh.JoinResult) string {
	if !res.Joined {
		return fmt.Sprintf("already joined as %s\n", res.Device)
	}
	if res.Login == "" {
		return fmt.Sprintf("joined as %s\n", res.Device)
	}
	return fmt.Sprintf("joined as %s (login %s)\n", res.Device, res.Login)
}
