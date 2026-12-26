package observe

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
)

func PsVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "ps",
		Summary: "list every session with its state, title and last line",
		Usage:   "op ps [<host>] [--launch] [--json]",
		Args:    []base.Arg{{Name: "host", Summary: sessions.HostArg}},
		Flags:   []base.Flag{{Name: "--launch", Summary: "show each session's launch line: agent and revision, model and effort, the harness command and the head of the appended prompt"}},
		Handler: func(c base.Call) (base.Result, error) {
			_, launch := c.Flags["--launch"]
			if len(c.Args) == 0 {
				return psAcross(deps, c)
			}
			host := c.Args[0]
			rows, held, err := sessions.PsHostLaunch(link.WithStart(context.Background()), deps, host, c.Trace, launch)
			if err != nil {
				return base.Result{}, err
			}
			var gaps []psSecretsGap
			if g := secretsGap(deps, host, held); g != nil {
				gaps = append(gaps, *g)
			}
			doc := struct {
				Sessions       []sessions.SessionRow `json:"sessions"`
				SecretsNotHeld []psSecretsGap        `json:"secrets_not_held,omitempty"`
			}{rows, gaps}
			text := psText(host, rows, time.Now(), sessions.NewQuoter(deps, c), launch) + psGapText(gaps)
			if launch {
				text += launchNotice(host, rows)
			}
			return base.Result{Text: text, Data: doc}, nil
		},
	}
}

const psPeerWait = 5 * time.Second

// psSecretsGap is a host whose node lacks secrets this machine binds to it.
type psSecretsGap struct {
	Host  string   `json:"host"`
	Names []string `json:"names"`
}

// secretsGap names the secrets bound to host in this machine's hosts.json that held lacks. It is
// nil when held is nil (an older node), the host has no binding, or nothing is missing. It is nil for
// local too: that node reads local's bindings from its own store at each start and resume.
func secretsGap(deps base.Deps, host string, held []string) *psSecretsGap {
	if held == nil || deps.StateDir == "" || host == hosts.Local {
		return nil
	}
	f, err := hosts.Load(deps.StateDir)
	if err != nil {
		return nil
	}
	h, ok := f.Find(host)
	if !ok {
		return nil
	}
	var missing []string
	for _, b := range h.Secrets {
		if !slices.Contains(held, b.Name) {
			missing = append(missing, b.Name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return &psSecretsGap{Host: host, Names: missing}
}

func psGapText(gaps []psSecretsGap) string {
	var b strings.Builder
	for _, g := range gaps {
		fmt.Fprintf(&b, "%s does not hold %s yet; run on the chief: op node sync %s\n",
			g.Host, strings.Join(g.Names, ", "), g.Host)
	}
	return b.String()
}

type psNodeError struct {
	Host  string `json:"host"`
	Error string `json:"error"`
}

// projectHosts returns the running container hosts made for a project.
// It asks each runtime once and never connects to a host; a runtime that does not answer drops its hosts.
func projectHosts(deps base.Deps) []hosts.Host {
	if deps.StateDir == "" {
		return nil
	}
	file, err := hosts.Load(deps.StateDir)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), link.LsTimeout)
	defer cancel()
	type group struct {
		rt    container.Runtime
		hosts []hosts.Host
	}
	var order []string
	groups := map[string]*group{}
	for _, h := range file.Hosts {
		if h.Kind != hosts.KindContainer || h.Container == nil || h.Container.Project == "" {
			continue
		}
		rt, err := hostenv.HostRuntime(deps, h)
		if err != nil {
			continue
		}
		key := h.Container.RuntimeName()
		if groups[key] == nil {
			groups[key] = &group{rt: rt}
			order = append(order, key)
		}
		groups[key].hosts = append(groups[key].hosts, h)
	}
	var running []hosts.Host
	for _, key := range order {
		g := groups[key]
		if hostenv.RuntimeCheck(ctx, g.rt) != nil {
			continue
		}
		names := make([]string, len(g.hosts))
		for i, h := range g.hosts {
			names[i] = h.Name
		}
		found, err := g.rt.List(ctx, names)
		if err != nil {
			continue
		}
		for _, h := range g.hosts {
			if slices.ContainsFunc(found, func(c container.Container) bool { return c.Name == h.Name && c.State == "running" }) {
				running = append(running, h)
			}
		}
	}
	return running
}

// psAcross lists local, then each online peer, asked in parallel. A peer that fails goes in nodes and
// on stderr; the exit stays 0. A node that cannot list peers (a worker may not; a node not joined)
// answers for itself alone. With --launch, local rows carry the launch line; a peer's node
// withholds it over the tailnet, so its rows carry none.
func psAcross(deps base.Deps, c base.Call) (base.Result, error) {
	trace := c.Trace
	_, launch := c.Flags["--launch"]
	var peers []string
	duplicates := map[string][]string{}
	if _, joined, err := mesh.LoadConfig(deps.StateDir); deps.StateDir != "" && err == nil && joined {
		ctx, cancel := context.WithTimeout(context.Background(), link.LsTimeout)
		res, err := link.AskPeers(ctx, deps, trace)
		cancel()
		var perr *protocol.Error
		switch {
		case err == nil:
			for _, p := range res.Peers {
				switch {
				case p.State != "online" || mesh.ValidName(p.Name) != nil:
				case p.Duplicate:
					duplicates[p.Name] = append(duplicates[p.Name], p.Device)
				default:
					peers = append(peers, p.Name)
				}
			}
		case errors.As(err, &perr) && perr.Code == protocol.CodeForbidden:
		default:
			fmt.Fprintf(os.Stderr, "op: no node rows: %v\n", err)
		}
	}
	hostsAsked := []string{hosts.Local}
	projectOf := map[string]string{}
	for _, h := range projectHosts(deps) {
		projectOf[h.Name] = h.Container.Project
		if _, dup := duplicates[h.Name]; !dup && !slices.Contains(peers, h.Name) {
			hostsAsked = append(hostsAsked, h.Name)
		}
	}
	hostsAsked = append(hostsAsked, peers...)
	type answer struct {
		rows []sessions.SessionRow
		held []string
		err  error
	}
	answers := make([]answer, len(hostsAsked))
	var wg sync.WaitGroup
	for i, h := range hostsAsked {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), psPeerWait)
			defer cancel()
			if h == hosts.Local {
				ctx = context.Background()
			}
			answers[i].rows, answers[i].held, answers[i].err = sessions.PsHostLaunch(ctx, deps, h, trace, launch)
			if ctx.Err() != nil && answers[i].err != nil {
				answers[i].err = fmt.Errorf("no answer in %s", psPeerWait)
			}
		}()
	}
	wg.Wait()
	if err := answers[0].err; err != nil {
		return base.Result{}, err
	}
	rows := []sessions.SessionRow{}
	var failed []psNodeError
	var gaps []psSecretsGap
	for i, a := range answers {
		if a.err == nil {
			for _, r := range a.rows {
				if project := projectOf[hostsAsked[i]]; project != "" && r.Project == "" {
					r.Project = project
				}
				rows = append(rows, r)
			}
			if g := secretsGap(deps, hostsAsked[i], a.held); g != nil {
				gaps = append(gaps, *g)
			}
			continue
		}
		msg := a.err.Error()
		var oe *base.Error
		if errors.As(a.err, &oe) {
			msg = oe.Message
		}
		failed = append(failed, psNodeError{hostsAsked[i], msg})
		fmt.Fprintf(os.Stderr, "op: no rows from %s: %s\n", sessions.OneLine(hostsAsked[i]), sessions.OneLine(msg))
	}
	for _, name := range slices.Sorted(maps.Keys(duplicates)) {
		msg := "two nodes answer to this name (" + strings.Join(duplicates[name], ", ") + ")"
		failed = append(failed, psNodeError{name, msg})
		fmt.Fprintf(os.Stderr, "op: no rows from %s: %s\n", sessions.OneLine(name), msg)
	}
	doc := struct {
		Sessions []sessions.SessionRow `json:"sessions"`
		Nodes    []psNodeError         `json:"nodes,omitempty"`

		SecretsNotHeld []psSecretsGap `json:"secrets_not_held,omitempty"`
	}{rows, failed, gaps}
	return base.Result{Text: psText(hosts.Local, rows, time.Now(), sessions.NewQuoter(deps, c), launch) + psGapText(gaps), Data: doc}, nil
}

func psText(host string, rows []sessions.SessionRow, now time.Time, q *sessions.Quoter, launch bool) string {
	if len(rows) == 0 {
		if host == hosts.Local {
			return "no sessions; start one with: op start local claude --dir <dir> \"…\"\n"
		}
		return fmt.Sprintf("no sessions on %s; start one with: op start %s claude --dir <dir> \"…\"\n", host, host)
	}
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	// The topic column shows only when a row carries the key: the node has the setting on.
	withTopic := slices.ContainsFunc(rows, func(r sessions.SessionRow) bool { return r.Topic != nil })
	// The node column shows only when a row names the node that runs its container.
	withNode := slices.ContainsFunc(rows, func(r sessions.SessionRow) bool { return r.Container != nil && r.Container.Node != "" })
	for _, r := range rows {
		target := r.Target
		if withNode {
			node := "-"
			if r.Container != nil && r.Container.Node != "" {
				node = sessions.OneLine(r.Container.Node)
			}
			target += "\t" + node
		}
		tool := sessions.OneLine(r.Tool)
		if r.Config != "" {
			tool += " · " + sessions.OneLine(r.Config)
		}
		title := sessions.OneLine(r.Title)
		model := sessions.OneLine(r.Model)
		if model == "" {
			model = "-"
		}
		if r.Effort != "" {
			model += " · " + sessions.OneLine(r.Effort)
		}
		if withTopic {
			title += "\t" + topicCell(r.Topic)
		}
		if q.Active() {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", target, tool, stateText(r.PsRow, now, true), sessions.Age(now.Sub(r.Since)), model, title)
			continue
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", target, tool, stateText(r.PsRow, now, false), sessions.Age(now.Sub(r.Since)), model, title, sessions.OneLine(noteOrLastLine(r.PsRow)))
	}
	w.Flush()
	if q.Active() {
		for _, r := range rows {
			b.WriteString(psBlocks(q, r))
		}
	}
	if launch {
		for _, r := range rows {
			b.WriteString(launchBlock(r))
		}
	}
	return b.String()
}

// launchBlock is the --launch block under a session row: the agent and its revision, the model
// and effort, the launch line, and the head of the appended prompt.
func launchBlock(r sessions.SessionRow) string {
	if r.Launch == nil {
		return ""
	}
	agent := r.Agent
	if agent == "" {
		agent = "-"
	}
	rev := r.AgentRevision
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if rev != "" {
		agent += " " + rev
	}
	model := sessions.OneLine(r.Model)
	if model == "" {
		model = "-"
	}
	effort := sessions.OneLine(r.Effort)
	if effort == "" {
		effort = "-"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s agent %s · model %s · effort %s\n", r.Target, agent, model, effort)
	fmt.Fprintf(&b, "%s\n", strings.Join(r.Launch.Argv, " "))
	if r.Launch.PromptHead != "" {
		for _, l := range strings.Split(r.Launch.PromptHead, "\n") {
			fmt.Fprintf(&b, "%s\n", l)
		}
	}
	return b.String()
}

// launchNotice is the --launch line for a host whose rows carry no launch: a peer over the
// tailnet withholds it, and a node older than this release reports none.
func launchNotice(host string, rows []sessions.SessionRow) string {
	if host != hosts.Local {
		return "launch: not shown over the tailnet\n"
	}
	if len(rows) == 0 {
		return ""
	}
	for _, r := range rows {
		if r.Launch != nil {
			return ""
		}
	}
	return "launch: this node does not report it\n"
}

// topicCell is the topic a row shows; - when the session holds none.
func topicCell(t *string) string {
	if t == nil || *t == "" {
		return "-"
	}
	return sessions.OneLine(*t)
}

func psBlocks(q *sessions.Quoter, r sessions.SessionRow) string {
	h, n, _ := strings.Cut(r.Target, "/")
	t := link.SessionTarget{Host: h, Name: n}
	out := ""
	if r.Note != "" {
		out = q.Block(t, "note", r.Note)
	} else {
		out = q.Block(t, "last line", r.LastLine)
	}
	if r.State == session.Stalled && r.Stall != nil {
		out += q.Block(t, "stalled tool call", r.Stall.ToolCall)
	}
	return out
}

func noteOrLastLine(r session.PsRow) string {
	if r.Note != "" {
		return r.Note
	}
	return r.LastLine
}

// stateText shows the reason beside an ended state: "dead (node_restart)", and the viewers and the
// pending questions of a live one: "attached (2 viewers, 1 question pending)".
func stateText(r session.PsRow, now time.Time, quoted bool) string {
	if r.State.Ended() {
		if r.Reason != "" {
			return fmt.Sprintf("%s (%s)", r.State, r.Reason)
		}
		return string(r.State)
	}
	var parts []string
	if r.State == session.Attached || r.Terminal && r.Viewers > 0 {
		parts = append(parts, viewersText(r, now))
	}
	if r.State == session.Stalled && r.Stall != nil {
		parts = append(parts, stallText(r.Stall, quoted))
	}
	switch r.PendingQuestions {
	case 0:
	case 1:
		parts = append(parts, "1 question pending")
	default:
		parts = append(parts, fmt.Sprintf("%d questions pending", r.PendingQuestions))
	}
	if len(parts) == 0 {
		return string(r.State)
	}
	return fmt.Sprintf("%s (%s)", r.State, strings.Join(parts, ", "))
}

// stallText is "tool_running: Bash: go test ./..." or "no_output".
func stallText(s *session.StallBrief, quoted bool) string {
	if s.ToolCall == "" || quoted {
		return s.Reason
	}
	return s.Reason + ": " + sessions.OneLine(s.ToolCall)
}

func viewersText(r session.PsRow, now time.Time) string {
	switch {
	case r.Viewers == 1:
		return "1 viewer"
	case r.Viewers > 1:
		return fmt.Sprintf("%d viewers", r.Viewers)
	case r.ViewersLeftAt != nil:
		return fmt.Sprintf("no viewer for %s", sessions.Age(now.Sub(*r.ViewersLeftAt)))
	}
	return "no viewer"
}

func PeekVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "peek",
		Summary: "print the last lines of a session's transcript",
		Usage:   "op peek <session> [-n <lines>] [--no-tools] [--json] | op peek <session> --follow [--json]",
		Args:    []base.Arg{{Name: "session", Summary: sessions.SessionArg + "; a name this node does not hold is looked up on the mesh", Required: true}},
		Flags: []base.Flag{
			{Name: base.CountFlagName, Value: "lines", Summary: fmt.Sprintf("how many lines, 1 to %d; default %d", session.MaxPeekLines, session.DefaultPeekLines)},
			{Name: "--no-tools", Summary: "leave out tool calls and results; keep the text turns"},
			{Name: "--follow", Summary: "follow the transcript until the session ends; not with -n or --no-tools; --json then gives {target, state, reason, lines}"},
		},
		Handler: func(c base.Call) (base.Result, error) {
			if _, ok := c.Flags["--follow"]; ok {
				if _, n := c.Flags[base.CountFlagName]; n {
					return base.Result{}, base.Usage("drop -n, or drop --follow", "--follow cannot be used with -n")
				}
				if _, nt := c.Flags["--no-tools"]; nt {
					return base.Result{}, base.Usage("drop --no-tools, or drop --follow", "--follow cannot be used with --no-tools")
				}
				return follow(deps)(c)
			}
			t, _, search, err := sessions.ParseReachTarget(c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			t.Host = link.NodeHost(deps, t.Host)
			n, err := base.CountFlag(c, "peek", "line", session.DefaultPeekLines, session.MaxPeekLines)
			if err != nil {
				return base.Result{}, err
			}
			var res session.PeekResult
			_, noTools := c.Flags["--no-tools"]
			t, err = sessions.Reach(deps, t, false, search, c.Trace, func(t link.SessionTarget) error {
				return link.CallNodeStarting(deps, t.Host, c.Trace, "peek", session.PeekParams{Name: t.Name, Lines: n, NoTools: noTools}, &res)
			})
			if err != nil {
				return base.Result{}, err
			}
			t = sessions.AnsweredTarget(t, res.Name)
			text := ""
			if len(res.Lines) > 0 {
				text = strings.Join(res.Lines, "\n") + "\n"
				text = peekText(sessions.NewQuoter(deps, c), t, n, text)
			}
			doc := struct {
				Target string        `json:"target"`
				State  session.State `json:"state"`
				Lines  []string      `json:"lines"`
			}{t.String(), res.State, res.Lines}
			return base.Result{Text: text, Data: doc}, nil
		},
	}
}

func peekText(q *sessions.Quoter, t link.SessionTarget, n int, text string) string {
	if q.Active() {
		return q.Block(t, fmt.Sprintf("last %d lines", n), text)
	}
	return text
}

// follow streams the watch method until the session ends: op peek --follow.
func follow(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		t, err := link.ParseSessionTarget(c.Args[0])
		if err != nil {
			return base.Result{}, err
		}
		conn, err := link.ConnectHost(context.Background(), deps, t.Host, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		defer conn.Close()

		q := sessions.NewQuoter(deps, c)
		var all []string
		onEvent := func(raw json.RawMessage) error {
			var ev session.WatchEvent
			if err := json.Unmarshal(raw, &ev); err != nil {
				return fmt.Errorf("decode a watch event: %w", err)
			}
			if c.JSON {
				all = append(all, ev.Lines...)
				return nil
			}
			if q.Active() {
				if _, err := io.WriteString(deps.Stdout, q.Block(t, "transcript", strings.Join(ev.Lines, "\n"))); err != nil {
					return fmt.Errorf("write to stdout: %w", err)
				}
				return nil
			}
			for _, l := range ev.Lines {
				if _, err := fmt.Fprintln(deps.Stdout, l); err != nil {
					return fmt.Errorf("write to stdout: %w", err)
				}
			}
			return nil
		}
		var res session.WatchResult
		err = conn.Stream(context.Background(), "watch", session.WatchParams{Name: t.Name}, onEvent, &res)
		if err != nil {
			return base.Result{}, sessions.StreamError(err, t)
		}
		t = sessions.AnsweredTarget(t, res.Name)
		if all == nil {
			all = []string{}
		}
		doc := struct {
			Target string        `json:"target"`
			State  session.State `json:"state"`
			Reason string        `json:"reason"`
			Lines  []string      `json:"lines"`
		}{t.String(), res.State, res.Reason, all}
		return base.Result{Data: doc}, nil
	}
}
