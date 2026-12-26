package chief

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/resume"
	"barelyworkingcode/operator/internal/cli/sessions"
	"barelyworkingcode/operator/internal/cli/start"

	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/chiefdir"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/session"
)

const (
	chiefFixHint  = "fix ~/.op/chief.json"
	chiefInitHint = "run: op chief set"
)

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "chief",
		Summary: "record the chief of staff's folder",
		Usage:   "op chief set",
		Subs: []base.Verb{
			{
				Name:    "set",
				Summary: "record the chief's folder, tool and configuration",
				Usage:   "op chief set [--dir <dir>] [--tool <claude|codex|pi|agy>] [--config <name>] [--assistant <project>] [--json]",
				Flags: []base.Flag{
					{Name: "--dir", Value: "dir", Summary: "the chief's folder, under your home folder; kept for later runs; default ~/chief"},
					{Name: "--tool", Value: "tool", Summary: "the chief's tool: claude, codex, pi or agy; kept for later runs; default claude"},
					{Name: "--config", Value: "name", Summary: "a configuration of the chief's tool, kept for later runs; \"\" clears it; default the tool's default"},
					{Name: "--assistant", Value: "project", Summary: "the project that backs Voice Mode, kept for later runs; \"\" clears it"},
				},
				Handler: chiefInit(deps),
			},
		},
	}
}

func chiefInit(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		home, err := os.UserHomeDir()
		if err != nil {
			return base.Result{}, base.Failed("set HOME", "cannot find your home folder: %v", err)
		}
		if dir, ok := c.Flags["--dir"]; ok && dir == "" {
			return base.Result{}, base.Usage("pass a folder: op chief set --dir <dir>", "--dir is empty")
		}
		if tool, ok := c.Flags["--tool"]; ok && tool == "" {
			return base.Result{}, base.Usage("pass one of "+strings.Join(chiefdir.Tools, ", "), "--tool is empty")
		}
		var config *string
		if v, ok := c.Flags["--config"]; ok {
			config = &v
		}
		var assistant *string
		if v, ok := c.Flags["--assistant"]; ok {
			assistant = &v
		}
		res, err := chiefdir.Init(chiefdir.Options{Dir: c.Flags["--dir"], Home: home, StateDir: deps.StateDir, Tool: c.Flags["--tool"], Config: config, Assistant: assistant})
		if err != nil {
			var cerr *chiefdir.Error
			if errors.As(err, &cerr) {
				code := base.CodeFailed
				if cerr.Kind == chiefdir.Usage {
					code = base.CodeUsage
				}
				return base.Result{}, &base.Error{Message: cerr.Message, Hint: cerr.Hint, Code: code}
			}
			return base.Result{}, base.Failed(chiefFixHint, "%v", err)
		}
		return base.Result{Text: chiefInitText(res), Data: res}, nil
	}
}

func chiefInitText(res chiefdir.Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "chief folder: %s\nchief tool: %s\n", res.Dir, res.Tool)
	if res.Config != "" {
		fmt.Fprintf(&b, "chief configuration: %s\n", res.Config)
	}
	if res.AssistantProject != "" {
		fmt.Fprintf(&b, "assistant project: %s\n", res.AssistantProject)
	}
	if res.Note != "" {
		fmt.Fprintf(&b, "%s\n", res.Note)
	}
	b.WriteString("run: op start chief\n")
	return b.String()
}

type chiefStarted struct {
	start.SessionStarted
	Started bool `json:"started"`
	Resumed bool `json:"resumed"`
}

type chiefResumed struct {
	Started       bool          `json:"started"`
	Resumed       bool          `json:"resumed"`
	Target        string        `json:"target"`
	Name          string        `json:"name"`
	State         session.State `json:"state"`
	Dir           string        `json:"dir"`
	UnansweredIDs []string      `json:"unanswered_ids"`
}

type chiefRunning struct {
	Started bool          `json:"started"`
	Target  string        `json:"target"`
	Name    string        `json:"name"`
	State   session.State `json:"state"`
	Dir     string        `json:"dir"`
}

func Start(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		// Nodes that wait for a chief pull as soon as one answers.
		chiefpin.Changed()
		dir, ok, err := chiefdir.Recorded(deps.StateDir)
		if err != nil {
			return base.Result{}, base.Usage(chiefFixHint, "%v", err)
		}
		notFound := func(format string, a ...any) error {
			return &base.Error{Message: fmt.Sprintf(format, a...), Hint: chiefInitHint, Code: base.CodeNotFound}
		}
		if !ok {
			return base.Result{}, notFound("no chief folder is recorded")
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return base.Result{}, notFound("the chief folder %s does not exist", dir)
		}
		tool, config, err := chiefdir.ReadTool(deps.StateDir)
		if err != nil {
			return base.Result{}, base.Usage(chiefFixHint, "%v", err)
		}
		rows, err := sessions.PsRows(context.Background(), deps, hosts.Local, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		want := resolvedDir(dir)
		for _, r := range rows {
			if (r.Role == session.SessionRoleChief || r.Role == session.SessionRoleLead) && r.State != session.Exited && r.State != session.Dead && resolvedDir(r.Dir) == want {
				return base.Result{
					Text: "chief already running: " + r.Target + "\n",
					Data: chiefRunning{Started: false, Target: r.Target, Name: r.Name, State: r.State, Dir: r.Dir},
				}, nil
			}
		}
		for _, r := range rows {
			if r.Name != session.ChiefAlias || r.Role != session.SessionRoleChief || (r.State != session.Exited && r.State != session.Dead) {
				continue
			}
			if resolvedDir(r.Dir) != want {
				return base.Result{}, &base.Error{
					Message: fmt.Sprintf("local/chief ended in %s, not in the chief folder %s", r.Dir, dir),
					Hint:    "run: op kill local/chief, then op start chief",
					Code:    base.CodeExists,
				}
			}
			// A chief record that names no configuration starts the tool's default, so the ran configuration is not compared.
			if r.Tool != tool || (config != "" && r.Config != config) {
				return base.Result{}, &base.Error{
					Message: fmt.Sprintf("local/chief ran %s, but chief.json records %s", toolLabel(r.Tool, r.Config), toolLabel(tool, config)),
					Hint:    "run: op kill local/chief, then op start chief",
					Code:    base.CodeExists,
				}
			}
			res, err := resume.ResumeSession(deps, link.SessionTarget{Host: hosts.Local, Name: r.Name}, c.Trace)
			if err != nil {
				return base.Result{}, err
			}
			return base.Result{
				Text: r.Target + "\n" + resume.UnansweredText(r.Target, res),
				Data: chiefResumed{Started: true, Resumed: true, Target: r.Target, Name: r.Name, State: res.State, Dir: r.Dir, UnansweredIDs: res.UnansweredIDs},
			}, nil
		}
		flags := map[string]string{"--dir": dir, "--role": session.SessionRoleChief, "--name": session.ChiefAlias}
		if config != "" {
			flags["--config"] = config
		}
		plan, err := start.PrepareStart(deps, base.Call{
			Args:  []string{hosts.Local, tool},
			Flags: flags,
			Trace: c.Trace,
		})
		if err != nil {
			return base.Result{}, err
		}
		started, err := start.SendStart(deps, c.Trace, plan)
		if err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: started.Target + "\n", Data: chiefStarted{started, true, false}}, nil
	}
}

func toolLabel(tool, config string) string {
	if config == "" {
		return tool
	}
	return tool + " " + config
}

// resolvedDir resolves links so a folder reached two ways compares equal; a path that cannot be
// resolved is compared cleaned.
func resolvedDir(dir string) string {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		return r
	}
	return filepath.Clean(dir)
}
