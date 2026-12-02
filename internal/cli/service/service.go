// Package service is op service add|ls|rm: the node's registry of the commands it offers (docs/DESIGN.md section 23).
package service

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"barelyworkingcode/operator/internal/hosts"
	svc "barelyworkingcode/operator/internal/service"
)

const fixHint = "fix ~/.op/services.json"

type added struct {
	Interface string    `json:"interface"`
	Updated   bool      `json:"updated"`
	Service   svc.Entry `json:"service"`
}

type removed struct {
	Interface string `json:"interface"`
	Removed   bool   `json:"removed"`
}

type listed struct {
	Host     string `json:"host"`
	Services any    `json:"services"`
}

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "service",
		Summary: "register the commands this node offers as named services",
		Usage:   "op service <add|ls|rm|test> ...",
		Subs: []base.Verb{
			{
				Name:    "add",
				Summary: "offer a command as a service; an interface already held is replaced",
				Usage:   "op service add <interface> --in <type>... --out <type>... --cmd <path> [--arg <arg>]... [--note <text>] [--external] [--max-input <MiB>] [--max-output <MiB>] [--timeout <s>] [--concurrency <n>] [--max-media <s>] [--json]",
				Args:    []base.Arg{{Name: "interface", Summary: "the service's name and version, such as stt/1", Required: true}},
				Flags: []base.Flag{
					{Name: "--in", Value: "type", Repeat: true, Summary: "a media type the command takes, such as audio/wav; repeat for up to 8"},
					{Name: "--out", Value: "type", Repeat: true, Summary: "a media type the command gives, such as text/plain; the first is the default; repeat for up to 8"},
					{Name: "--cmd", Value: "path", Summary: "the absolute path of the executable file to run, once per job"},
					{Name: "--arg", Value: "arg", Repeat: true, Summary: "a literal argument for the command; one each, repeat for more; ps shows it, so put no secret here"},
					{Name: "--note", Value: "text", Summary: "a line for a person, such as a hardware hint; at most 200 characters"},
					{Name: "--external", Summary: "the command sends data off the tailnet; you declare it, op does not check"},
					{Name: "--max-input", Value: "MiB", Summary: "the largest input, 1 to 256 (default 32)"},
					{Name: "--max-output", Value: "MiB", Summary: "the largest output, 1 to 256 (default 32)"},
					{Name: "--timeout", Value: "s", Summary: "kill a job after this many seconds, 1 to 3600 (default 300)"},
					{Name: "--concurrency", Value: "n", Summary: "jobs that run at once, 1 to 4 (default 1)"},
					{Name: "--max-media", Value: "s", Summary: "the longest recording a page should send, 0 to 86400 seconds; 0 is unset"},
				},
				Handler: add(deps),
			},
			{
				Name:    "ls",
				Summary: "list the services of this node, or the descriptors of a peer",
				Usage:   "op service ls [--host <name>] [--json]",
				Flags:   []base.Flag{{Name: "--host", Value: "name", Summary: "list the descriptors a peer node offers; its command lines stay on that node"}},
				Handler: ls(deps),
			},
			{
				Name:    "rm",
				Summary: "stop offering a service",
				Usage:   "op service rm <interface> [--json]",
				Args:    []base.Arg{{Name: "interface", Summary: "the service's name and version", Required: true}},
				Handler: rm(deps),
			},
			testVerb(deps),
		},
	}
}

func add(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		e, err := entryFromFlags(c)
		if err != nil {
			return base.Result{}, err
		}
		if err := checkExecutable(e.Cmd[0]); err != nil {
			return base.Result{}, err
		}
		updated, err := svc.NewStore(deps.StateDir).Put(e)
		if err != nil {
			return base.Result{}, base.Failed(fixHint+", then run the command again", "%v", err)
		}
		verb := "added"
		if updated {
			verb = "updated"
		}
		text := fmt.Sprintf("%s %s: %s\n", verb, e.Interface, e.Cmd[0])
		return base.Result{Text: text, Data: added{Interface: e.Interface, Updated: updated, Service: e}}, nil
	}
}

// entryFromFlags builds the entry a call describes and runs every rule that needs no disk.
func entryFromFlags(c base.Call) (svc.Entry, error) {
	e := svc.Entry{}
	e.Interface = c.Args[0]
	e.In, e.Out, e.Note = c.Lists["--in"], c.Lists["--out"], c.Flags["--note"]
	_, e.External = c.Flags["--external"]
	cmd, ok := c.Flags["--cmd"]
	if !ok {
		return e, base.Usage("pass the program: --cmd /opt/whisper/run.sh", "op service add needs --cmd")
	}
	e.Cmd = append([]string{cmd}, c.Lists["--arg"]...)
	e = e.WithDefaults()
	for _, f := range []struct {
		flag string
		set  func(n int64)
		mul  int64
		span string
	}{
		{"--max-input", func(n int64) { e.Limits.MaxInputBytes = n }, 1 << 20, "1..256"},
		{"--max-output", func(n int64) { e.Limits.MaxOutputBytes = n }, 1 << 20, "1..256"},
		{"--timeout", func(n int64) { e.Limits.TimeoutS = int(n) }, 1, "1..3600"},
		{"--concurrency", func(n int64) { e.Limits.Concurrency = int(n) }, 1, "1..4"},
		{"--max-media", func(n int64) { e.Limits.MaxMediaS = int(n) }, 1, "0..86400"},
	} {
		v, given := c.Flags[f.flag]
		if !given {
			continue
		}
		n, err := strconv.ParseInt(v, 10, 32)
		if errors.Is(err, strconv.ErrRange) {
			return e, base.Usage("pass "+f.span, "%s %q is out of range %s", f.flag, v, f.span)
		}
		if err != nil {
			return e, base.Usage("pass a whole number", "%s %q is not a whole number", f.flag, v)
		}
		if f.mul > 1 && n > 0 {
			n *= f.mul
		}
		f.set(n)
	}
	if err := e.Validate(); err != nil {
		return e, base.Usage("run: op help service add", "%v", err)
	}
	return e, nil
}

// checkExecutable: the command is an absolute path to a regular file the node user can run. On Windows
// it is a .exe: cmd.exe would re-read the arguments of a .bat or .cmd file.
func checkExecutable(path string) error {
	if runtime.GOOS == "windows" {
		if !strings.EqualFold(filepath.Ext(path), ".exe") {
			return base.Usage("point --cmd at a .exe file", "--cmd %q is not a .exe file", path)
		}
	} else if !filepath.IsAbs(path) && !hosts.IsWindowsAbs(path) {
		return base.Usage("pass an absolute path", "--cmd %q is not an absolute path", path)
	}
	info, err := os.Stat(path)
	switch {
	case err != nil:
		return base.Usage("point --cmd at an executable file", "--cmd %q cannot be read: %v", path, err)
	case !info.Mode().IsRegular():
		return base.Usage("point --cmd at an executable file, not a folder or a device", "--cmd %q is not a regular file", path)
	case runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0:
		return base.Usage("run: chmod +x "+path, "--cmd %q is not executable", path)
	}
	return nil
}

func ls(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		host := c.Flags["--host"]
		if host != "" && host != hosts.Local {
			return lsPeer(deps, c, host)
		}
		entries, err := svc.NewStore(deps.StateDir).Load()
		if err != nil {
			return base.Result{}, base.Failed(fixHint, "%v", err)
		}
		if entries == nil {
			entries = []svc.Entry{}
		}
		var b strings.Builder
		if len(entries) == 0 {
			b.WriteString("no services registered; add one: op service add <interface> --in <type> --out <type> --cmd <path>\n")
		}
		for _, e := range entries {
			fmt.Fprintf(&b, "%s  in %s  out %s  %s\n", e.Interface, strings.Join(e.In, ","), strings.Join(e.Out, ","), strings.Join(e.Cmd, " "))
		}
		return base.Result{Text: b.String(), Data: listed{Host: hosts.Local, Services: entries}}, nil
	}
}

func lsPeer(deps base.Deps, c base.Call, host string) (base.Result, error) {
	ctx := context.Background()
	conn, err := link.ConnectHost(ctx, deps, host, c.Trace)
	if err != nil {
		return base.Result{}, err
	}
	defer conn.Close()
	var res svc.ListResult
	if err := conn.Call(ctx, "service.list", struct{}{}, &res); err != nil {
		return base.Result{}, link.NodeCallError(host, err)
	}
	var b strings.Builder
	if len(res.Services) == 0 {
		fmt.Fprintf(&b, "%s: no services\n", host)
	}
	for _, d := range res.Services {
		line := fmt.Sprintf("%s  in %s  out %s", d.Interface, strings.Join(d.In, ","), strings.Join(d.Out, ","))
		if d.External {
			line += "  external"
		}
		if d.Note != "" {
			line += "  " + strconv.Quote(d.Note)
		}
		fmt.Fprintf(&b, "%s: %s\n", host, line)
	}
	return base.Result{Text: b.String(), Data: listed{Host: host, Services: res.Services}}, nil
}

func rm(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		iface := c.Args[0]
		gone, err := svc.NewStore(deps.StateDir).Remove(iface)
		if err != nil {
			return base.Result{}, base.Failed(fixHint+", then run the command again", "%v", err)
		}
		text := "removed " + iface + "\n"
		if !gone {
			text = iface + " is not registered; nothing removed\n"
		}
		return base.Result{Text: text, Data: removed{Interface: iface, Removed: gone}}, nil
	}
}
