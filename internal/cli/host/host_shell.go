package host

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"

	"context"
	"encoding/json"
	"io"
	"os"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/term"
)

func hostShellVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "shell",
		Summary: "open a shell in a host, or run a command there",
		Usage:   "op container shell <name> [--env NAME]... [-- command...]",
		Args: []base.Arg{
			{Name: "name", Summary: "the host name", Required: true},
			{Name: "command", Summary: "the command to run; bash when omitted", Variadic: true},
		},
		Flags: []base.Flag{
			{Name: "--env", Value: "NAME", Summary: "give the command your value of NAME; the name only, never NAME=value; repeatable", Repeat: true},
		},
		Handler: hostShell(deps),
	}
}

func validEnvName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r == '_', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// hostEnvNamesSyntax never echoes a rejected argument: a token passed by mistake
// would land in the error text, the log and the screen.
func hostEnvNamesSyntax(raw []string) ([]string, error) {
	for _, n := range raw {
		if !validEnvName(n) {
			return nil, base.Usage("export the value, then pass only its name: export NAME; op container shell <name> --env NAME",
				"--env takes a variable name, not a value")
		}
	}
	return raw, nil
}

func hostEnvSet(deps base.Deps, names []string) error {
	lookup := deps.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	for i, n := range names {
		if _, ok := lookup(n); !ok {
			// Position only: a token passed by mistake can pass the name check.
			return base.Failed("export the variable, pass only its name, and check the order of your --env flags",
				"--env #%d is not set in your environment", i+1)
		}
	}
	return nil
}

func hostShell(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if c.JSON {
			return base.Result{}, base.Usage("run: op container shell <name> without --json; the output belongs to the command",
				"container shell takes no --json")
		}
		name := c.Args[0]
		names, err := hostEnvNamesSyntax(c.Lists["--env"])
		if err != nil {
			return base.Result{}, err
		}
		ctx := context.Background()
		file, err := hostenv.HostSetupFor(deps, ctx, name)
		if err != nil {
			return base.Result{}, err
		}
		if h, ok := file.Find(name); ok && h.Kind == hosts.KindNode {
			return hostShellNode(deps, ctx, h, c, names)
		}
		h, err := hostenv.HostFind(file, name, "shell")
		if err != nil {
			return base.Result{}, err
		}
		rt, err := hostenv.HostRuntime(deps, h)
		if err != nil {
			return base.Result{}, err
		}
		if err := hostEnvSet(deps, names); err != nil {
			return base.Result{}, err
		}
		state, err := hostenv.HostState(ctx, rt, name)
		if err != nil {
			return base.Result{}, err
		}
		switch state {
		case "missing":
			return base.Result{}, hostenv.MissingContainer(name)
		case "stopped":
			return base.Result{}, base.Failed("run: op container up "+name, "host %q is not running", name)
		}
		if !rt.Capabilities().Exec {
			return hostShellChannel(deps, ctx, h, c, names)
		}
		command := c.Args[1:]
		if len(command) == 0 {
			command = []string{"bash"}
		}
		var stdin io.Reader
		if deps.Stdin != nil {
			stdin = deps.Stdin
		}
		code, err := rt.Exec(ctx, name, container.ExecSpec{
			Args: command, User: hostenv.HostUser, Dir: hostenv.HostWork, EnvNames: names,
			Interactive: true, TTY: link.IsTerminal(stdin),
			Stdin: stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		})
		if err != nil {
			return base.Result{}, hostenv.HostRuntimeError(rt, err)
		}
		return base.Result{Exit: code}, nil
	}
}

// hostSetTailnetVerb adds --tailnet-name to the verb that binds secrets. The name is checked before
// anything is written, so a refusal changes nothing; with --secret too, the secrets go first.
func hostSetTailnetVerb(deps base.Deps, v base.Verb) base.Verb {
	secrets := v.Handler
	v.Usage = "op container set <name> [--secret <secret>[=env:<VAR>]]... [--no-secret <secret>]... [--tailnet-name <name>] [--json]"
	v.Summary = "bind secrets to launches on a host, unbind them, or record a node host's tailnet name"
	v.Flags = append(v.Flags, base.Flag{Name: "--tailnet-name", Value: "name", Summary: "the node's name on the tailnet; \"\" clears it"})
	v.Handler = func(c base.Call) (base.Result, error) {
		name, has := c.Flags["--tailnet-name"]
		if !has {
			return secrets(c)
		}
		file, err := hostenv.HostLoad(deps)
		if err != nil {
			return base.Result{}, err
		}
		h, ok := file.Find(c.Args[0])
		if !ok {
			return base.Result{}, hostenv.HostNotFound(c.Args[0])
		}
		if h.Kind != hosts.KindNode {
			return base.Result{}, base.Usage("run: op help container set", "host %q is not a node host: --tailnet-name does not apply", h.Name)
		}
		var tn *hosts.Tailnet
		if name != "" {
			if err := hosts.ValidTailnetName(name); err != nil {
				return base.Result{}, base.Usage("use a-z, 0-9 and -, 1 to 63 characters", "%v", err)
			}
			tn = &hosts.Tailnet{Name: name}
		}
		var res base.Result
		if len(c.Lists["--secret"]) > 0 || len(c.Lists["--no-secret"]) > 0 {
			if res, err = secrets(c); err != nil {
				return base.Result{}, err
			}
		}
		if err := link.SetTailnet(deps, h.Name, tn); err != nil {
			return base.Result{}, err
		}
		if res.Data != nil {
			return res, nil
		}
		text := "tailnet name of " + h.Name + " cleared\n"
		if tn != nil {
			text = "tailnet name of " + h.Name + ": " + tn.Name + "\n"
		}
		return base.Result{Text: text, Data: map[string]any{"host": h.Name, "tailnet": tn}}, nil
	}
	return v
}

// hostShellNode opens the shell of a node host over the tailnet.
func hostShellNode(deps base.Deps, ctx context.Context, h hosts.Host, c base.Call, envNames []string) (base.Result, error) {
	if len(envNames) > 0 {
		return base.Result{}, base.Usage("run the command with the variable set on the host", "host %q is a node: --env does not apply", h.Name)
	}
	conn, err := link.ReachNode(ctx, deps, h, c.Trace)
	if err != nil {
		return base.Result{}, err
	}
	defer conn.Close()
	return hostShellTailnet(ctx, deps, h, conn, c)
}

// hostShellTailnet runs the shell method and relays bytes until the process ends.
func hostShellTailnet(ctx context.Context, deps base.Deps, h hosts.Host, conn *client.Conn, c base.Call) (res base.Result, err error) {
	var in io.Reader
	if deps.Stdin != nil {
		in = deps.Stdin
	}
	params := protocol.ShellParams{Argv: c.Args[1:]}
	var tty *os.File
	if f, ok := in.(*os.File); ok && link.IsTerminal(in) {
		tty = f
		size, err := term.GetSize(f)
		if err != nil {
			return base.Result{}, base.Failed("run it in a terminal, or pass the command after --", "%v", err)
		}
		params.TTY, params.Cols, params.Rows = true, int(size.Cols), int(size.Rows)
	}
	if params.Argv == nil {
		params.Argv = []string{}
	}
	stream, err := conn.OpenBytes(ctx, "shell", params)
	if err != nil {
		return base.Result{}, link.NodeCallError(h.Name, err)
	}
	var resized <-chan struct{}
	src := in
	if tty != nil {
		keys, rs, stop := term.AttachInput(tty)
		defer stop()
		mode, err := term.MakeRaw(tty)
		if err != nil {
			_ = stream.End()
			return base.Result{}, base.Failed("run it in a terminal, or pass the command after --", "%v", err)
		}
		defer func() { _ = term.Restore(tty, mode) }()
		src, resized = keys, rs
	}
	go relayShellInput(src, stream)

	for {
		select {
		case f, ok := <-stream.Frames():
			if !ok {
				return base.Result{}, base.Failed("run: op node ls", "the connection to %s ended before the command did", h.Name)
			}
			switch f.Type {
			case protocol.TypeData:
				_, _ = os.Stdout.Write(f.Data)
			case protocol.TypeControl:
				var ctl protocol.ShellControl
				if json.Unmarshal(f.Control, &ctl) == nil && ctl.Kind == protocol.ShellControlStderr {
					_, _ = os.Stderr.Write(ctl.Data)
				}
			case protocol.TypeResponse:
				var end protocol.ShellEnd
				if err := json.Unmarshal(f.Result, &end); err != nil {
					return base.Result{}, base.Failed("run: op node ls", "decode the shell result of %s: %v", h.Name, err)
				}
				return base.Result{Exit: end.Exit}, nil
			case protocol.TypeError:
				return base.Result{}, link.NodeCallError(h.Name, f.Error)
			case protocol.TypeEnd:
				return base.Result{}, base.Failed("run: op node ls", "the connection to %s ended before the command did", h.Name)
			}
		case <-resized:
			if size, err := term.GetSize(tty); err == nil {
				_ = stream.Control(protocol.ShellControl{Kind: protocol.ShellControlResize, Cols: int(size.Cols), Rows: int(size.Rows)})
			}
		}
	}
}

// relayShellInput sends what the caller types, or pipes in, to the process. The end of input is the
// caller's end; with no input at all it comes at once.
func relayShellInput(src io.Reader, stream *client.ByteStream) {
	if src != nil {
		buf := make([]byte, protocol.MaxDataBytes)
		for {
			n, err := src.Read(buf)
			if n > 0 && stream.Data(buf[:n]) != nil {
				return
			}
			if err != nil {
				break
			}
		}
	}
	_ = stream.End()
}

// hostShellChannel is op container shell on an engine that cannot exec: the node's own shell method, over
// the channel. The node runs the command as its own user, so no environment can be handed in.
func hostShellChannel(deps base.Deps, ctx context.Context, h hosts.Host, c base.Call, envNames []string) (base.Result, error) {
	if len(envNames) > 0 {
		return base.Result{}, base.Usage("run: op container shell "+h.Name+" without --env",
			"host %q runs on an engine that cannot pass --env into a running VM", h.Name)
	}
	conn, release, err := hostenv.HostConnect(ctx, deps, h, c.Trace)
	if err != nil {
		return base.Result{}, err
	}
	defer release()
	defer conn.Close()
	return hostShellTailnet(ctx, deps, h, conn, c)
}
