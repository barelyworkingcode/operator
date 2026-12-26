package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/protocol"
)

const (
	exitCodesTopic   = "exit-codes"
	helpProbeTimeout = 2 * time.Second
	offlineHelpNote  = "no local node is running; showing bootstrap verbs. run: op help --all for the full list\n"
)

type verbScope struct {
	Method  string
	Local   bool
	Offline bool
}

// verbScopes maps every non-hidden leaf verb path (v.Name joined by spaces) to its primary RPC method
// in internal/authz/roles.go and whether it is local or available without a running daemon.
var verbScopes = map[string]verbScope{
	// Session verbs
	"start":     {Method: "start"},
	"stop":      {Method: "stop"},
	"cancel":    {Method: "cancel"},
	"resume":    {Method: "resume"},
	"kill":      {Method: "kill"},
	"attach":    {Method: "attach"},
	"send":      {Method: "send"},
	"slash":     {Method: "slash"},
	"wait":      {Method: "wait"},
	"ps":        {Method: "ps"},
	"peek":      {Method: "peek"},
	"logs":      {Method: "logs"},
	"stats":     {Method: "stats"},
	"trace":     {Method: "trace"},
	"assets":    {Method: "assets"},
	"questions": {Method: "questions"},
	"answer":    {Method: "answer"},
	"rename":    {Method: "rename"},
	"pair add":  {Method: "pair"},
	"pair rm":   {Method: "unpair"},
	"pair ls":   {Method: "pairs"},
	"ask":       {Method: "ask"},
	"note":      {Method: "note"},
	"waiting":   {Method: "waiting.set"},
	"whoami":    {Method: "hello"},

	// Commands
	"agent ls":            {Method: "agent.ls"},
	"agent show":          {Method: "agent.show"},
	"chief set":           {Offline: true},
	"container ls":        {},
	"container add":       {},
	"container up":        {},
	"container down":      {Method: "node.down"},
	"container rm":        {},
	"container show":      {},
	"container set":       {},
	"container shell":     {Method: "shell"},
	"goal add":            {Method: "goal.add"},
	"goal ls":             {Method: "goal.ls"},
	"goal done":           {Method: "goal.done"},
	"goal rm":             {Method: "goal.rm"},
	"schedule add":        {Method: "schedule.add"},
	"schedule ls":         {Method: "schedule.ls"},
	"schedule rm":         {Method: "schedule.rm"},
	"schedule run":        {Method: "schedule.run"},
	"snapshot":            {Method: "snapshot"},
	"port add":            {Method: "port.add"},
	"port ls":             {Method: "port.ls"},
	"port rm":             {Method: "port.rm"},
	"port share define":   {Method: "share.add"},
	"port share ls":       {Method: "share.ls"},
	"port share enable":   {Method: "share.enable"},
	"port share disable":  {Method: "share.disable"},
	"port share rm":       {Method: "share.rm"},
	"help":                {Local: true, Offline: true},
	"mcp add":             {Method: "mcp.put"},
	"mcp call":            {Method: "mcp.call"},
	"mcp use":             {Method: "mcp.via.call"},
	"mcp ls":              {Method: "mcp.ls"},
	"mcp rm":              {Method: "mcp.rm"},
	"node up":             {Offline: true},
	"node down":           {Method: "node.down"},
	"node add":            {},
	"node rm":             {},
	"node set":            {Method: "node.set"},
	"node sweep":          {Method: "node.sweep"},
	"node jobs ls":        {Method: "node.jobs"},
	"node jobs run":       {Method: "node.jobs.run"},
	"node sync":           {Method: "config.nudge"},
	"node show":           {Offline: true},
	"node join":           {Method: "mesh.join", Offline: true},
	"node leave":          {Method: "mesh.leave"},
	"node top":            {Method: "node.stats"},
	"node restart":        {Method: "node.restart"},
	"node repair":         {Offline: true},
	"node ls":             {Method: "mesh.peers"},
	"node refusals":       {Method: "refusals"},
	"notify test":         {Method: "notify.test"},
	"notify send":         {Method: "notify.send"},
	"notify log":          {Method: "notify.log"},
	"owner login":         {Method: "login.begin"},
	"owner status":        {Method: "login.status"},
	"owner passkey":       {Method: "passkey.add"},
	"owner recovery":      {Method: "passkey.recovery"},
	"owner approve":       {Method: "approve"},
	"page link":           {Method: "page.link"},
	"page focus":          {Method: "page.focus"},
	"page apps":           {Method: "page.apps"},
	"page counts":         {},
	"page mockup":         {Method: "mockup.open"},
	"page open":           {Method: "page.open"},
	"cp":                  {Method: "file.write"},
	"project create":      {Method: "project.put"},
	"project set":         {Method: "project.put"},
	"project launch":      {Method: "project.start"},
	"project ls":          {Method: "project.ls"},
	"project show":        {Method: "project.ls"},
	"project rm":          {Method: "project.rm"},
	"project grant add":   {Method: "grant.put"},
	"project grant rm":    {Method: "grant.rm"},
	"project grant ls":    {Method: "grant.ls"},
	"project rotate":      {Method: "credential.rotate"},
	"release add":         {Method: "owner.allow"},
	"release ls":          {},
	"secret add":          {},
	"secret ls":           {},
	"secret rm":           {Method: "owner.allow"},
	"service add":         {Method: "service.put"},
	"service ls":          {Method: "service.list"},
	"service rm":          {Method: "service.put"},
	"service test":        {Method: "service.submit"},
	"setup":               {Method: "mesh.join", Offline: true},
	"tool config add":     {Method: "tool.config.put"},
	"tool config rm":      {Method: "tool.config.rm"},
	"tool config default": {Method: "tool.config.default"},
	"tool show":           {},
	"tool add":            {},
	"tool ls":             {},
	"tool rm":             {},
	"topic new":           {Method: "topic.new"},
	"topic ls":            {Method: "topic.ls"},
	"topic show":          {Method: "topic.show"},
	"topic log":           {Method: "topic.log"},
	"topic rename":        {Method: "topic.rename"},
	"topic done":          {Method: "topic.done"},
	"topic reopen":        {Method: "topic.reopen"},
	"topic members":       {Method: "topic.members"},
	"topic audit":         {Method: "topic.audit"},
	"usage":               {Method: "usage"},
	"version":             {Local: true, Offline: true},
}

type verbSummary struct {
	Name    string `json:"name"`
	Summary string `json:"summary"`
}

type verbHelp struct {
	Name    string          `json:"name"`
	Summary string          `json:"summary"`
	Usage   string          `json:"usage"`
	Args    []base.Arg      `json:"arguments"`
	Flags   []base.Flag     `json:"flags"`
	Subs    []verbSummary   `json:"subverbs,omitempty"`
	Exits   []base.ExitCode `json:"exit_codes,omitempty"`
}

// verbExits are the exit codes of the verbs that list their own, keyed by the words of the usage
// line up to its first argument or flag.
var verbExits = map[string][]base.ExitCode{
	"node repair": {
		{Code: base.CodeOK, Name: "ok", Meaning: "the node answers after the repair and nothing is in could_not_fix"},
		{Code: base.CodeFailed, Name: "failed", Meaning: "a step could not be fixed, or the node is not up; the report says which"},
		{Code: base.CodeUsage, Name: "usage", Meaning: "not macOS or Linux; run inside a session; the live node and no --live; a bad OP_REPAIR_KILL_WAIT; an unknown flag"},
	},
	"node restart": {
		{Code: base.CodeOK, Name: "ok", Meaning: "the node restarted and answers"},
		{Code: base.CodeFailed, Name: "failed", Meaning: "sessions are working or waiting, or questions are open, and --force is not set; the node rolled back; the node did not report within 90 seconds"},
		{Code: base.CodeUsage, Name: "usage", Meaning: "the live node and no --live; an unknown flag"},
		{Code: base.CodeForbidden, Name: "forbidden", Meaning: "a worker session, a caller its role does not allow, or the owner said no to --live (a chief asks first); nothing was done"},
	},
}

func verbKey(v base.Verb) string {
	var words []string
	for _, w := range strings.Fields(v.Usage) {
		if w == "op" {
			continue
		}
		if strings.HasPrefix(w, "[") || strings.HasPrefix(w, "<") || strings.HasPrefix(w, "-") {
			break
		}
		words = append(words, w)
	}
	return strings.Join(words, " ")
}

// helpVerb takes the verb slice by pointer so help lists itself.
func helpVerb(deps base.Deps, verbs *[]base.Verb) base.Verb {
	return base.Verb{
		Name:    "help",
		Summary: "list verbs, or show one verb's usage, or the exit codes",
		Usage:   "op help [verb [sub-verb ...]|exit-codes] [--all] [--json]",
		Args:    []base.Arg{{Name: "topic", Summary: "a verb name, then optionally its sub-verbs; or exit-codes", Variadic: true}},
		Flags:   []base.Flag{{Name: "--all", Summary: "list every visible verb, even when no local node is running (not available to workers)"}},
		Handler: func(c base.Call) (base.Result, error) {
			if _, all := c.Flags["--all"]; all {
				if len(c.Args) > 0 {
					return base.Result{}, base.Usage("run: op help help", "op help --all: unexpected argument")
				}
				caller, online := helpCaller(deps, c.Trace)
				if online {
					if kind, scoped := helpRoleKind(caller); scoped {
						msg, hint := authz.Refusal(caller.Session, kind, "help --all")
						return base.Result{}, &base.Error{Message: msg, Hint: hint, Code: base.CodeForbidden}
					}
				}
				return helpList(*verbs, ""), nil
			}
			if len(c.Args) == 0 {
				scoped, online := scopeVerbs(deps, c.Trace, *verbs)
				note := ""
				if !online {
					note = offlineHelpNote
				}
				return helpList(scoped, note), nil
			}
			if c.Args[0] == exitCodesTopic {
				if len(c.Args) > 1 {
					return base.Result{}, base.Usage("run: op help help", "op help exit-codes: unexpected argument")
				}
				return helpExitCodes(), nil
			}
			var found base.Verb
			matched := false
			var pathParts []string
			for _, v := range *verbs {
				if v.Name != c.Args[0] {
					continue
				}
				matched = true
				pathParts = []string{v.Name}
				for _, name := range c.Args[1:] {
					sub, ok := v.Sub(name)
					if !ok {
						return base.Result{}, base.Usage("run: op help "+verbKey(v), "op help %s: not a sub-verb of %s", name, verbKey(v))
					}
					v = sub
					pathParts = append(pathParts, v.Name)
				}
				found = v
				break
			}
			if !matched {
				return base.Result{}, base.Usage("run: op help", "op help: not a verb or topic")
			}
			if found.Hidden {
				return helpFor(found), nil
			}
			caller, online := helpCaller(deps, c.Trace)
			if !online {
				if len(pathParts) == 1 && found.Name == "node" {
					if filtered, ok := filterVerb(found, found.Name, allowOffline); ok {
						return helpFor(filtered), nil
					}
				}
				return helpFor(found), nil
			}
			kind, scoped := helpRoleKind(caller)
			if !scoped {
				return helpFor(found), nil
			}
			path := strings.Join(pathParts, " ")
			filtered, ok := filterVerb(found, path, allowCaller(caller))
			if !ok {
				msg, hint := authz.Refusal(caller.Session, kind, path)
				return base.Result{}, &base.Error{Message: msg, Hint: hint, Code: base.CodeForbidden}
			}
			return helpFor(filtered), nil
		},
	}
}

func helpCaller(deps base.Deps, trace string) (protocol.Caller, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), helpProbeTimeout)
	defer cancel()
	conn, ok := link.ProbeLocal(ctx, deps, trace)
	if !ok {
		return protocol.Caller{}, false
	}
	caller := conn.Hello.Caller
	_ = conn.Close()
	return caller, true
}

func helpRoleKind(c protocol.Caller) (string, bool) {
	switch {
	case c.Role == protocol.RoleOperator:
		return "", false
	case c.Role == protocol.RoleChief && !c.Lead:
		return "", false
	case c.Role == protocol.RoleChief && c.Lead:
		return "lead", true
	default:
		return "worker", true
	}
}

func allowOffline(s verbScope) bool { return s.Offline || s.Local }

func allowCaller(c protocol.Caller) func(verbScope) bool {
	return func(s verbScope) bool {
		return s.Local || authz.Allows(c, s.Method)
	}
}

func filterVerb(v base.Verb, path string, allow func(verbScope) bool) (base.Verb, bool) {
	if v.Hidden {
		return base.Verb{}, false
	}
	if len(v.Subs) == 0 {
		s, ok := verbScopes[path]
		if !ok || !allow(s) {
			return base.Verb{}, false
		}
		return v, true
	}
	var kept []base.Verb
	for _, sub := range v.Subs {
		if f, ok := filterVerb(sub, path+" "+sub.Name, allow); ok {
			kept = append(kept, f)
		}
	}
	if len(kept) == 0 {
		return base.Verb{}, false
	}
	v.Subs = kept
	return v, true
}

func filterVerbs(verbs []base.Verb, allow func(verbScope) bool) []base.Verb {
	var out []base.Verb
	for _, v := range verbs {
		if f, ok := filterVerb(v, v.Name, allow); ok {
			out = append(out, f)
		}
	}
	return out
}

func scopeVerbs(deps base.Deps, trace string, verbs []base.Verb) ([]base.Verb, bool) {
	caller, online := helpCaller(deps, trace)
	if !online {
		return filterVerbs(verbs, allowOffline), false
	}
	if _, scoped := helpRoleKind(caller); !scoped {
		return verbs, true
	}
	return filterVerbs(verbs, allowCaller(caller)), true
}

// sessionVerbs is the order of the verbs that act on a session; they head the list.
var sessionVerbs = []string{"start", "stop", "cancel", "resume", "kill", "attach", "send", "slash", "wait", "ps", "peek", "logs", "stats", "trace", "assets", "questions", "answer", "rename", "pair", "ask", "note", "waiting", "whoami"}

// listedVerbs splits the visible verbs into the session verbs, in their fixed order, and the rest, by name.
func listedVerbs(verbs []base.Verb) (sessions, rest []base.Verb) {
	for _, name := range sessionVerbs {
		for _, v := range verbs {
			if v.Name == name && !v.Hidden {
				sessions = append(sessions, v)
			}
		}
	}
	for _, v := range verbs {
		if !v.Hidden && !slices.Contains(sessionVerbs, v.Name) {
			rest = append(rest, v)
		}
	}
	slices.SortFunc(rest, func(a, b base.Verb) int { return strings.Compare(a.Name, b.Name) })
	return sessions, rest
}

func verbListText(verbs []base.Verb) string {
	sessions, rest := listedVerbs(verbs)
	var b strings.Builder
	wrote := false
	for _, block := range []struct {
		title string
		verbs []base.Verb
	}{{"sessions:", sessions}, {"commands:", rest}} {
		if len(block.verbs) == 0 {
			continue
		}
		if wrote {
			b.WriteString("\n")
		}
		wrote = true
		b.WriteString(block.title + "\n")
		for _, v := range block.verbs {
			fmt.Fprintf(&b, "  %-10s %s\n", v.Name, v.Summary)
		}
	}
	if wrote {
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "help topics:\n  %-10s %s\n", exitCodesTopic, "the exit-code table")
	return b.String()
}

func subListText(v base.Verb) string {
	var b strings.Builder
	fmt.Fprintf(&b, "sub-verbs of %s:\n", v.Name)
	for _, s := range subSummaries(v) {
		fmt.Fprintf(&b, "  %-10s %s\n", s.Name, s.Summary)
	}
	return b.String()
}

func subSummaries(v base.Verb) []verbSummary {
	var rows []verbSummary
	for _, s := range v.Subs {
		if s.Hidden {
			continue
		}
		rows = append(rows, verbSummary{s.Name, s.Summary})
		for _, child := range subSummaries(s) {
			rows = append(rows, verbSummary{s.Name + " " + child.Name, child.Summary})
		}
	}
	return rows
}

func helpList(verbs []base.Verb, note string) base.Result {
	sessions, rest := listedVerbs(verbs)
	rows := []verbSummary{}
	for _, v := range append(sessions, rest...) {
		rows = append(rows, verbSummary{v.Name, v.Summary})
	}
	text := verbListText(verbs) + "\nrun: op help <verb>\n" + note
	return base.Result{Text: text, Data: map[string]any{"verbs": rows}}
}

func helpFor(v base.Verb) base.Result {
	flags := append(append([]base.Flag{}, v.Flags...), base.JSONFlag)
	args := append([]base.Arg{}, v.Args...)
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n", v.Usage, v.Summary)
	var subs []verbSummary
	if len(v.Subs) > 0 {
		b.WriteString("\n" + subListText(v))
		subs = subSummaries(v)
		fmt.Fprintf(&b, "\nrun: op help %s <sub-verb>\n", verbKey(v))
	}
	if len(args) > 0 || len(v.Subs) == 0 {
		b.WriteString("\narguments:\n")
	}
	if len(args) == 0 && len(v.Subs) == 0 {
		b.WriteString("  (none)\n")
	}
	for _, a := range args {
		req := "optional"
		if a.Required {
			req = "required"
		}
		name := a.Name
		if a.Variadic {
			name += "..."
		}
		fmt.Fprintf(&b, "  <%s>  %s (%s)\n", name, a.Summary, req)
	}
	b.WriteString("\nflags:\n")
	for _, f := range flags {
		name := f.Name
		if f.Value != "" {
			name += " <" + f.Value + ">"
		}
		fmt.Fprintf(&b, "  %s  %s\n", name, f.Summary)
	}
	exits := verbExits[verbKey(v)]
	if len(exits) > 0 {
		b.WriteString("\nExit codes:\n")
		for _, e := range exits {
			fmt.Fprintf(&b, "  %d  %s  %s\n", e.Code, e.Name, e.Meaning)
		}
	}
	return base.Result{Text: b.String(), Data: verbHelp{v.Name, v.Summary, v.Usage, args, flags, subs, exits}}
}

func helpExitCodes() base.Result {
	var b strings.Builder
	for _, e := range base.ExitCodes {
		fmt.Fprintf(&b, "%d  %s  %s\n", e.Code, e.Name, e.Meaning)
	}
	return base.Result{Text: b.String(), Data: map[string]any{"exit_codes": base.ExitCodes}}
}
