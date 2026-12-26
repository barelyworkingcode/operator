// Package topic is op topic: the verbs that make, show, rename and close a topic.
package topic

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/agent"
	"barelyworkingcode/operator/internal/chiefdir"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/topic"
)

// Verb reaches the node on every sub-verb: the node refuses a worker, and logs the decision.
func Verb(deps base.Deps) base.Verb {
	idArg := base.Arg{Name: "id", Summary: "a topic id, P#N, or the last 6 hex of a random id", Required: true}
	titleArg := base.Arg{Name: "title", Summary: "the topic's title, one line of at most 80 characters", Required: true}
	return base.Verb{
		Name:    "topic",
		Summary: "make, list, show, rename and close the topics that group messages by the work",
		Usage:   "op topic new|ls|show|log|rename|done|reopen|members|audit ...",
		Subs: []base.Verb{
			{
				Name:    "new",
				Summary: "make a topic with one PM and print its id",
				Usage:   `op topic new "<title>" [--agent <name>] [--project <name>] [--brief <file> | --post <file>] [--issue <N> [--workflow <name>]] [--tool <name>] [--model <name>] [--effort <level>] [--json]`,
				Args:    []base.Arg{titleArg},
				Flags: []base.Flag{
					{Name: "--project", Value: "name", Summary: "project name and, for a local project, its folder"},
					{Name: "--agent", Value: "name", Summary: "named agent instructions for the PM"},
					{Name: "--brief", Value: "file", Summary: "UTF-8 file for the PM first message; given with --workflow, it replaces the run line"},
					{Name: "--post", Value: "file", Summary: "UTF-8 file for a post: the topic opens with no PM until the owner's first send"},
					{Name: "--workflow", Value: "name", Summary: "workflow for the PM first brief; requires --issue"},
					{Name: "--issue", Value: "N", Summary: "positive issue number to record on the topic"},
					{Name: "--tool", Value: "name", Summary: "lead's tool: claude, codex, pi or agy; default the chief's recorded tool"},
					{Name: "--model", Value: "name", Summary: "lead's model; default the tool's own"},
					{Name: "--effort", Value: "level", Summary: "lead's reasoning effort (for tools whose adapter takes it: claude, codex, agy); default the tool's own"},
				},
				Handler: newTopic(deps),
			},
			{
				Name:    "ls",
				Summary: "list every topic",
				Usage:   "op topic ls [--json]",
				Handler: ls(deps),
			},
			{
				Name:    "show",
				Summary: "print a topic and its participants",
				Usage:   "op topic show <id> [--json]",
				Args:    []base.Arg{{Name: "id", Summary: "a topic id, P#N, or the last 6 hex of a random id"}},
				Handler: resolved(deps, false, show(deps)),
			},
			{
				Name:    "log",
				Summary: "print a topic's message log, in order; --json then writes one object per line",
				Usage:   "op topic log <id> [--after <n>] [--json]",
				Args:    []base.Arg{{Name: "id", Summary: "a topic id, or general", Required: true}},
				Flags:   []base.Flag{{Name: "--after", Value: "n", Summary: "print only the lines numbered above n"}},
				Handler: resolved(deps, true, topicLog(deps)),
			},
			{
				Name:    "rename",
				Summary: "change a topic's title",
				Usage:   `op topic rename <id> "<title>" [--json]`,
				Args:    []base.Arg{idArg, titleArg},
				Handler: resolved(deps, false, rename(deps)),
			},
			{
				Name:    "done",
				Summary: "close a topic and unbind its workers; op topic reopen <id> reopens it",
				Usage:   "op topic done <id> [--force] [--json]",
				Args:    []base.Arg{idArg},
				Flags:   []base.Flag{{Name: "--force", Summary: "discard unpushed or uncommitted work in the topic's containers"}},
				Handler: resolved(deps, false, done(deps)),
			},
			{
				Name:    "reopen",
				Summary: "reopen a done topic and hold it open until op topic done; deletes nothing",
				Usage:   "op topic reopen <id> [--json]",
				Args:    []base.Arg{idArg},
				Handler: resolved(deps, false, reopen(deps)),
			},
			{
				Name:    "members",
				Summary: "list the sessions bound to your own topic: target, agent, state",
				Usage:   "op topic members [--json]",
				Handler: members(deps),
			},
			{
				Name:    "audit",
				Summary: "print who started, stopped, resumed or killed the sessions of a topic; no message text",
				Usage:   "op topic audit <id> [--after <n>] [--json]",
				Args:    []base.Arg{idArg},
				Flags:   []base.Flag{{Name: "--after", Value: "n", Summary: "print only the rows numbered above n"}},
				Handler: resolved(deps, false, audit(deps)),
			},
		},
	}
}

func checkID(id string) error {
	if !topic.ValidID(id) {
		return base.Usage("a topic id looks like 1a2b3c4d-5e6f70; see: op topic ls", "%q is not a topic id", id)
	}
	return nil
}

func newTopic(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if topic.CleanTitle(c.Args[0]) == "" {
			return base.Result{}, base.Usage(`op topic new "<title>"`, "say what the topic is about")
		}
		projectName := ""
		if name, ok := c.Flags["--project"]; ok {
			if err := project.ValidName(name); err != nil {
				return base.Result{}, base.Usage("run: op project ls", "%v", err)
			}
			projectName = name
		}
		brief := ""
		if file, ok := c.Flags["--brief"]; ok {
			var err error
			if brief, err = firstMessageFile("brief", file); err != nil {
				return base.Result{}, err
			}
		}
		post := ""
		if file, ok := c.Flags["--post"]; ok {
			for _, other := range []string{"--brief", "--workflow", "--issue", "--agent"} {
				if _, ok := c.Flags[other]; ok {
					return base.Result{}, base.Usage(`op topic new "<title>" --post <file>`, "--post cannot be combined with %s", other)
				}
			}
			var err error
			if post, err = firstMessageFile("post", file); err != nil {
				return base.Result{}, err
			}
		}
		workflow, hasWorkflow := c.Flags["--workflow"]
		issueText, hasIssue := c.Flags["--issue"]
		if hasWorkflow && !hasIssue {
			return base.Result{}, base.Usage("", "--workflow requires --issue")
		}
		if hasWorkflow && workflow == "" {
			return base.Result{}, base.Usage("", "workflow must be a name of 1 to 64 letters, digits, underscores or hyphens")
		}
		issue := 0
		if hasIssue {
			var err error
			issue, err = strconv.Atoi(issueText)
			if err != nil || issue <= 0 {
				return base.Result{}, base.Usage("", "issue must be a positive integer")
			}
		}
		if err := session.ValidateTopicBrief(workflow, issue); err != nil {
			return base.Result{}, base.Usage("", "%s", err)
		}
		toolName := ""
		if v, ok := c.Flags["--tool"]; ok {
			if !chiefdir.ValidTool(v) {
				return base.Result{}, base.Usage("pass one of "+strings.Join(chiefdir.Tools, ", "), "unknown lead tool %q", v)
			}
			toolName = v
		}
		modelName, err := sessions.ValidModelFlag(c, `op topic new "<title>" --model <name>`)
		if err != nil {
			return base.Result{}, err
		}
		effort, hasEffort := c.Flags["--effort"]
		var snapshot *agent.Snapshot
		if name, ok := c.Flags["--agent"]; ok {
			var err error
			if snapshot, err = sessions.ResolveAgent(deps, c.Trace, name, "run: op agent ls"); err != nil {
				return base.Result{}, err
			}
		}
		params := session.TopicNewParams{
			TopicParams: session.TopicParams{Title: c.Args[0]},
			Workflow:    workflow,
			Issue:       issue,
			Agent:       snapshot,
			Brief:       brief,
			Post:        post,
			Project:     projectName,
			Tool:        toolName,
			Model:       modelName,
			Effort:      effort,
		}
		var wire any = params
		if hasEffort && effort == "" {
			// Forward an explicit empty --effort so the node rejects it with the resolved adapter's valid levels.
			wire = struct {
				session.TopicNewParams
				Effort string `json:"effort"`
			}{TopicNewParams: params}
		}
		var rec topic.Record
		if err := link.CallLocal(deps, c, "topic.new", wire, &rec); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: rec.ID + "\n", Data: rec}, nil
	}
}

// firstMessageFile reads the --brief or --post file: UTF-8 of 1 to 65536 bytes, never stdin.
func firstMessageFile(kind, file string) (string, error) {
	data, err := os.ReadFile(file)
	if file == "-" || err != nil || len(data) == 0 || len(data) > 65536 || !utf8.Valid(data) {
		return "", base.Usage("use a UTF-8 file of 1 to 65536 bytes", "invalid %s file %q", kind, file)
	}
	return string(data), nil
}

func ls(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		var res session.TopicsResult
		if err := link.CallLocal(deps, c, "topic.ls", struct{}{}, &res); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: listText(res.Topics), Data: res}, nil
	}
}

func show(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if len(c.Args) == 0 {
			return base.Result{}, base.Usage("run: op topic ls", "missing argument <id>")
		}
		var rec topic.Record
		if err := link.CallLocal(deps, c, "topic.show", session.TopicParams{ID: c.Args[0]}, &rec); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: showText(rec), Data: rec}, nil
	}
}

func rename(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if topic.CleanTitle(c.Args[1]) == "" {
			return base.Result{}, base.Usage(`op topic rename <id> "<title>"`, "say what the topic is about")
		}
		var rec topic.Record
		if err := link.CallLocal(deps, c, "topic.rename", session.TopicParams{ID: c.Args[0], Title: c.Args[1]}, &rec); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: fmt.Sprintf("renamed %s: %s\n", rec.ID, rec.Title), Data: rec}, nil
	}
}

func done(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		_, force := c.Flags["--force"]
		var rec session.TopicDoneResult
		if err := link.CallLocal(deps, c, "topic.done", session.TopicParams{ID: c.Args[0], Force: force}, &rec); err != nil {
			return base.Result{}, err
		}
		for _, warning := range rec.Warnings {
			fmt.Fprintln(os.Stderr, "warning: "+warning)
		}
		result := base.Result{Text: "done " + rec.ID + "\n", Data: rec}
		for _, removed := range rec.Containers {
			result.Text += "removed worker " + removed + "\n"
		}
		for _, node := range rec.PendingReap {
			result.Text += "pending: " + node + " (removal finishes when it returns)\n"
		}
		return result, nil
	}
}

func reopen(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		var rec topic.Record
		if err := link.CallLocal(deps, c, "topic.reopen", session.TopicParams{ID: c.Args[0]}, &rec); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: "reopened " + rec.ID + "\n", Data: rec}, nil
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func listText(recs []topic.Record) string {
	if len(recs) == 0 {
		return "no topics; make one with: op topic new \"<title>\"\n"
	}
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	for _, r := range recs {
		fmt.Fprintf(w, "%s\t%s\t%s\n", r.ID, stateText(r), oneLine(r.Title))
	}
	w.Flush()
	return b.String()
}

func showText(r topic.Record) string {
	lead := r.Lead
	if lead == "" {
		lead = "-"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "id: %s\nstatus: %s\ntitle: %s\npm: %s\n", r.ID, stateText(r), oneLine(r.Title), lead)
	if len(r.PendingReap) > 0 {
		fmt.Fprintf(&b, "pending removal: %s\n", strings.Join(r.PendingReap, ", "))
	}
	if len(r.Participants) == 0 {
		b.WriteString("participants: none\n")
		return b.String()
	}
	b.WriteString("participants:\n")
	for _, p := range r.Participants {
		fmt.Fprintf(&b, "  %s  %s\n", oneLine(p.Session), oneLine(p.Harness))
	}
	return b.String()
}

func stateText(r topic.Record) string {
	if r.WaitingOnOwner {
		return r.Status + " (waiting on owner)"
	}
	return r.Status
}

// resolved turns the topic argument into a full id before the handler runs.
func resolved(deps base.Deps, allowGeneral bool, h func(base.Call) (base.Result, error)) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if len(c.Args) > 0 && !(allowGeneral && c.Args[0] == topic.GeneralID) {
			if c.Args[0] == topic.GeneralID {
				return base.Result{}, checkID(c.Args[0])
			}
			id, err := link.TopicID(deps, c.Trace, c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			c.Args = append([]string{id}, c.Args[1:]...)
		}
		return h(c)
	}
}
