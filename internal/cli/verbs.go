package cli

import (
	"barelyworkingcode/operator/internal/cli/agent"
	"barelyworkingcode/operator/internal/cli/answer"
	"barelyworkingcode/operator/internal/cli/assets"
	"barelyworkingcode/operator/internal/cli/attach"
	"barelyworkingcode/operator/internal/cli/auth"
	"barelyworkingcode/operator/internal/cli/base"
	clicancel "barelyworkingcode/operator/internal/cli/cancel"
	"barelyworkingcode/operator/internal/cli/chief"
	"barelyworkingcode/operator/internal/cli/cp"
	"barelyworkingcode/operator/internal/cli/events"
	"barelyworkingcode/operator/internal/cli/gitcred"
	"barelyworkingcode/operator/internal/cli/goal"
	"barelyworkingcode/operator/internal/cli/host"
	mcpcli "barelyworkingcode/operator/internal/cli/mcp"
	clinode "barelyworkingcode/operator/internal/cli/node"
	"barelyworkingcode/operator/internal/cli/notify"
	"barelyworkingcode/operator/internal/cli/observe"
	"barelyworkingcode/operator/internal/cli/page"
	"barelyworkingcode/operator/internal/cli/pair"
	"barelyworkingcode/operator/internal/cli/port"
	projectcli "barelyworkingcode/operator/internal/cli/project"
	"barelyworkingcode/operator/internal/cli/release"
	"barelyworkingcode/operator/internal/cli/resume"
	"barelyworkingcode/operator/internal/cli/schedule"
	"barelyworkingcode/operator/internal/cli/secret"
	"barelyworkingcode/operator/internal/cli/self"
	"barelyworkingcode/operator/internal/cli/send"
	servicecli "barelyworkingcode/operator/internal/cli/service"
	"barelyworkingcode/operator/internal/cli/setup"
	"barelyworkingcode/operator/internal/cli/snapshot"
	"barelyworkingcode/operator/internal/cli/start"
	"barelyworkingcode/operator/internal/cli/stats"
	"barelyworkingcode/operator/internal/cli/tool"
	topiccli "barelyworkingcode/operator/internal/cli/topic"
	"barelyworkingcode/operator/internal/cli/trace"
	"barelyworkingcode/operator/internal/cli/usage"
	"barelyworkingcode/operator/internal/cli/wait"
	"barelyworkingcode/operator/internal/cli/whoami"

	"bytes"

	"barelyworkingcode/operator/internal/buildinfo"
)

func Verbs(deps base.Deps) []base.Verb {
	verbs := []base.Verb{
		{
			Name:    "version",
			Summary: "print the build version, commit and target",
			Usage:   "op version [--json]",
			Handler: versionHandler,
		},
		usage.Verb(deps),
		agent.Verb(deps),
		host.Verb(deps),
		secret.Verb(deps),
		release.Verb(deps),
		tool.Verb(deps),
		mcpcli.Verb(deps),
		projectcli.Verb(deps), // reaches the node on every sub-verb, so the node refuses a worker and logs the decision
		servicecli.Verb(deps),
		setup.Verb(deps),
		page.Verb(deps),
		cp.Verb(deps),
		chief.Verb(deps),
		goal.Verb(deps),
		schedule.Verb(deps),
		snapshot.Verb(deps),
		port.Verb(deps),
		topiccli.Verb(deps), // reaches the node on every sub-verb, so the node refuses a worker and logs the decision
		clinode.Verb(deps),
		gitcred.Verb(deps),
		startVerb(deps),
		start.StopVerb(deps),
		clicancel.Verb(deps),
		resume.Verb(deps),
		resume.KillVerb(deps),
		observe.PsVerb(deps),
		observe.PeekVerb(deps),
		assets.Verb(deps),
		send.Verb(deps),
		send.SlashVerb(deps),
		attach.Verb(deps),
		wait.Verb(deps),
		answer.QuestionsVerb(deps),
		answer.Verb(deps),
		notify.Verb(deps),
		events.LogsVerb(deps),
		stats.Verb(deps),
		trace.Verb(deps),
		self.NoteVerb(deps),
		self.AskVerb(deps),
		self.RenameVerb(deps),
		self.WaitingVerb(deps),
		whoami.Verb(deps),
		auth.OwnerVerb(deps),
		pair.Verb(deps),
	}
	verbs = append(verbs, helpVerb(deps, &verbs))
	return verbs
}

func versionHandler(base.Call) (base.Result, error) {
	info := buildinfo.Current()
	var buf bytes.Buffer
	if err := info.WriteText(&buf); err != nil {
		return base.Result{}, err
	}
	return base.Result{Text: buf.String(), Data: info}, nil
}

// startVerb makes op start chief run the chief's start handler; any other argument list is the plain start.
func startVerb(deps base.Deps) base.Verb {
	v := start.Verb(deps)
	plain, chiefStart := v.Handler, chief.Start(deps)
	v.Handler = func(c base.Call) (base.Result, error) {
		if len(c.Args) > 0 && c.Args[0] == "chief" {
			if len(c.Args) > 1 {
				return base.Result{}, base.Usage("run: op start chief", "op start chief takes no tool or message")
			}
			return chiefStart(c)
		}
		return plain(c)
	}
	return v
}
