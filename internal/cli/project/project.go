package project

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/vault"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/session"
)

const defaultNote = "the default project has no secrets and takes any folder: op start local <tool> --dir <dir>"

type projectListed struct {
	Node     string            `json:"node"`
	Projects []project.Project `json:"projects"`
	Default  struct {
		Implicit bool `json:"implicit"`
	} `json:"default"`
}

type projectShown struct {
	Node     string           `json:"node"`
	Project  *project.Project `json:"project,omitempty"`
	EnvHash  string           `json:"env_hash,omitempty"`
	Implicit bool             `json:"implicit,omitempty"`
}

type projectSaved struct {
	Node     string          `json:"node"`
	Project  project.Project `json:"project"`
	Updated  bool            `json:"updated"`
	Warnings []string        `json:"warnings,omitempty"`
}

type projectRemoved struct {
	Node    string `json:"node"`
	Removed string `json:"removed"`
}

func Verb(deps base.Deps) base.Verb {
	nameArg := base.Arg{Name: "name", Summary: "the project name", Required: true}
	containerFlags := []base.Flag{
		{Name: "--mode", Value: "mode", Summary: "run the tool in a container: persistent (kept) or ephemeral (thrown away); the host defaults to the project name"},
		{Name: "--host", Value: "host", Summary: "the container host name; the mode defaults to ephemeral"},
		{Name: "--isolation", Value: "standard|vm", Summary: "standard (default) is a shared-kernel container; vm runs the project in its own VM and is refused where no engine gives one"},
		{Name: "--adapter", Value: "adapter", Summary: "claude, codex, pi, agy or terminal, for a tool with no built-in adapter"},
		{Name: "--tool-path", Value: "path", Summary: "the tool's absolute path inside the container"},
	}
	sourceFlags := []base.Flag{
		{Name: "--git-url", Value: "url", Summary: "the HTTPS Git source; an empty value clears it"},
		{Name: "--git-branch", Value: "branch", Summary: "the source branch; an empty value selects the remote default"},
	}
	envFlags := []base.Flag{
		{Name: "--env-file", Value: "path", Summary: "JSON file with the worker environment spec; \"\" clears env"},
		{Name: "--cpus", Value: "n", Summary: "worker vCPUs; 0 resets to default"},
		{Name: "--memory", Value: "size", Summary: "worker memory limit (e.g. 4g); \"\" resets to default"},
		{Name: "--base-linux", Value: "ref", Summary: "Linux base image for worker builds"},
		{Name: "--base-macos", Value: "vm", Summary: "macOS base VM image for worker builds"},
		{Name: "--env-tool", Value: "k=v", Repeat: true, Summary: "add or update a tool (name=version) in the worker environment"},
		{Name: "--rm-env-tool", Value: "name", Repeat: true, Summary: "remove a tool from the worker environment"},
		{Name: "--setup-linux", Value: "cmd", Repeat: true, Summary: "append a Linux setup command to the worker environment"},
		{Name: "--setup-macos", Value: "cmd", Repeat: true, Summary: "append a macOS setup command to the worker environment"},
		{Name: "--clear-setup", Summary: "clear all Linux and macOS setup commands from the worker environment"},
	}
	configFlag := base.Flag{Name: "--config", Value: "name", Summary: "a configuration of the tool; the tool's default when none; \"\" clears it"}
	scopeFlag := base.Flag{Name: "--scope", Value: "global|local", Summary: "project scope: global (Git-backed, assigned via --nodes) or local (assigned to one --node)"}
	nodeFlag := base.Flag{Name: "--node", Value: "node", Summary: "the node a local project belongs to (defaults to this machine's node name on create); \"\" clears it"}
	nodesFlag := base.Flag{Name: "--nodes", Value: "nodes", Summary: "comma-separated nodes assigned a global project; \"\" clears the list"}
	secretFlag := base.Flag{Name: "--secret", Value: "secret=env:VAR", Repeat: true, Summary: "give the tool a stored secret in an environment variable"}
	v := base.Verb{
		Name:    "project",
		Summary: "name a folder or Git source and a tool, and the secrets the tool gets",
		Usage:   "op project <create|set|launch|ls|show|rm|grant|rotate> ...",
		Subs: []base.Verb{
			{
				Name:    "create",
				Summary: "record a project on this node",
				Usage:   "op project create <name> --scope <global|local> [--dir <dir>] --tool <tool> [--node <node>] [--nodes <n>[,<n>...]] [--git-url <url>] [--git-branch <branch>] [--config <name>] [--secret <secret>=env:<VAR>]... [--mode <persistent|ephemeral>] [--host <host>] [--isolation <standard|vm>] [--adapter <a>] [--tool-path <path>] [--json]",
				Args:    []base.Arg{nameArg},
				Flags: append(append([]base.Flag{
					scopeFlag,
					{Name: "--dir", Value: "dir", Summary: "the folder the tool works in: an absolute path, ~ or ~/<folder>, expanded on the node at each launch"},
					{Name: "--tool", Value: "tool", Summary: "a tool recorded on this node"},
					nodeFlag,
					nodesFlag,
					configFlag,
					secretFlag,
				}, containerFlags...), sourceFlags...),
				Handler: create(deps),
			},
			{
				Name:    "set",
				Summary: "change a project's scope, nodes, folder, Git source, tool, secrets, worker mode, environment, allowed hosts or container",
				Usage:   "op project set <name> [--scope <global|local>] [--dir <dir>] [--tool <tool>] [--node <node>] [--nodes <n>[,<n>...]] [--git-url <url>] [--git-branch <branch>] [--config <name>] [--secret <secret>=env:<VAR>]... [--no-secret <secret>]... [--mode <persistent|ephemeral>] [--host <host>] [--isolation <standard|vm>] [--adapter <a>] [--tool-path <path>] [--no-container] [--workers <host|container|vm|inherit>] [--mount|--no-mount] [--summary|--no-summary] [--service <interface>]... [--no-service <interface>]... [--hosts <host>[,<host>...]] [--env-file <path>] [--cpus <n>] [--memory <size>] [--base-linux <ref>] [--base-macos <vm>] [--env-tool <k=v>]... [--rm-env-tool <k>]... [--setup-linux <cmd>]... [--setup-macos <cmd>]... [--clear-setup] [--json]",
				Args:    []base.Arg{nameArg},
				Flags: append(append(append([]base.Flag{
					scopeFlag,
					{Name: "--dir", Value: "dir", Summary: "the new folder"},
					{Name: "--tool", Value: "tool", Summary: "the new tool"},
					nodeFlag,
					nodesFlag,
					configFlag,
					secretFlag,
					{Name: "--no-secret", Value: "secret", Repeat: true, Summary: "stop giving the tool this secret; the secret stays in the store"},
					{Name: "--workers", Value: "host|container|vm|inherit", Summary: "where project workers run; inherit uses the node setting"},
					{Name: "--mount", Summary: "mount the project's folder read-write at /work in its container workers, in place of a clone"},
					{Name: "--no-mount", Summary: "give container workers a clone again"},
					{Name: "--summary", Summary: "let the node's summary/1 summarize this project's topics (the default)"},
					{Name: "--no-summary", Summary: "keep the text of this project's topics from summary/1"},
					{Name: "--service", Value: "interface", Repeat: true, Summary: "let the project's container workers call this service on the node that made them"},
					{Name: "--no-service", Value: "interface", Repeat: true, Summary: "take that back"},
					{Name: "--hosts", Value: "hosts", Summary: "comma-separated hosts this project's workers may run on; \"\" clears the list"},
					{Name: "--no-container", Summary: "run the tool on the node itself: clears host, mode, adapter and tool path"},
				}, containerFlags...), sourceFlags...), envFlags...),
				Handler: set(deps),
			},
			launchVerb(deps),
			{
				Name:    "ls",
				Summary: "list a node's projects",
				Usage:   "op project ls [<node>] [--json]",
				Args:    []base.Arg{{Name: "node", Summary: "the node; this one by default"}},
				Handler: ls(deps),
			},
			{
				Name:    "show",
				Summary: "show one project",
				Usage:   "op project show [<node>/]<name> [--json]",
				Args:    []base.Arg{{Name: "project", Summary: "[<node>/]<name>", Required: true}},
				Handler: show(deps),
			},
			{
				Name:    "rm",
				Summary: "remove a project; its secrets stay in the store",
				Usage:   "op project rm <name> [--json]",
				Args:    []base.Arg{nameArg},
				Handler: rm(deps),
			},
		},
	}
	v.Subs = append(v.Subs, grantVerbs(deps)...)
	return v
}

func nameError(err error) error {
	if errors.Is(err, project.ErrInvalid) {
		if strings.Contains(err.Error(), "implicit") {
			return base.Usage("the default project is implicit", "%q is not a project name", project.Default)
		}
		return base.Usage("a project name uses a-z, 0-9 and -, starts with a letter or digit, up to 41 characters", "%v", err)
	}
	return err
}

// parseBinding reads <secret>=env:<VAR>. A project delivers secrets in the environment only.
func parseBinding(arg string) (project.Binding, error) {
	name, env, err := vault.ParseEnvBinding(arg,
		"write --secret <secret>=env:<VAR>",
		"a binding is <secret>=env:<VAR>: a project delivers secrets in the environment only",
		"a variable name uses letters, digits and _")
	if err != nil {
		return project.Binding{}, err
	}
	return project.Binding{Secret: name, Env: env}, nil
}

func parseBindings(args []string) ([]project.Binding, error) {
	var out []project.Binding
	for _, a := range args {
		b, err := parseBinding(a)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// secretNotes names each bound secret the node's store does not hold. The store is on this machine,
// and create and set run here.
func secretNotes(deps base.Deps, bindings []project.Binding) []string {
	var notes []string
	for _, b := range bindings {
		if have, err := vault.SecretStored(deps, b.Secret); err == nil && !have {
			notes = append(notes, fmt.Sprintf("secret %q is not stored on this node; run: op secret add %s", b.Secret, b.Secret))
		}
	}
	return notes
}

func saved(deps base.Deps, p project.Project, res session.ProjectPutResult) base.Result {
	warnings := append(res.Warnings, secretNotes(deps, p.Bindings)...)
	var b strings.Builder
	fmt.Fprintln(&b, p.Name)
	for _, w := range warnings {
		fmt.Fprintln(&b, "note: "+w)
	}
	return base.Result{Text: b.String(), Data: projectSaved{Node: hosts.Local, Project: p, Updated: res.Updated, Warnings: warnings}}
}

var containerFlagNames = []string{"--mode", "--host", "--isolation", "--adapter", "--tool-path"}

// applyContainer sets the container fields the flags name. A mode alone makes the host the project's
// name; a host alone makes the mode ephemeral. The other three need a host or mode.
func applyContainer(p *project.Project, flags map[string]string) error {
	var given []string
	for _, f := range containerFlagNames {
		if _, ok := flags[f]; ok {
			given = append(given, f)
		}
	}
	if _, no := flags["--no-container"]; no {
		if len(given) > 0 {
			return base.Usage("pass --no-container alone", "--no-container clears the container fields and cannot go with %s", strings.Join(given, ", "))
		}
		p.Host, p.Mode, p.Isolation, p.Adapter, p.ToolPath = "", "", "", "", ""
		return nil
	}
	if v, ok := flags["--mode"]; ok {
		p.Mode = v
	}
	if v, ok := flags["--host"]; ok {
		p.Host = v
	}
	if v, ok := flags["--isolation"]; ok {
		p.Isolation = v
	}
	if v, ok := flags["--adapter"]; ok {
		p.Adapter = v
	}
	if v, ok := flags["--tool-path"]; ok {
		p.ToolPath = v
	}
	if p.Host == "" && p.Mode != "" {
		p.Host = p.Name
	}
	if p.Host != "" && p.Mode == "" {
		p.Mode = project.ModeEphemeral
	}
	if p.Host == "" && len(given) > 0 {
		return base.Usage("add --mode ephemeral or --host <host>", "%s needs a container host or mode", strings.Join(given, ", "))
	}
	return nil
}

func applyEnv(p *project.Project, flags map[string]string, lists map[string][]string) error {
	envFile, hasEnvFile := flags["--env-file"]
	cpusStr, hasCPUs := flags["--cpus"]
	memStr, hasMem := flags["--memory"]
	baseLinux, hasBaseLinux := flags["--base-linux"]
	baseMacOS, hasBaseMacOS := flags["--base-macos"]
	_, hasClearSetup := flags["--clear-setup"]
	envTools := lists["--env-tool"]
	rmTools := lists["--rm-env-tool"]
	setupLinux := lists["--setup-linux"]
	setupMacOS := lists["--setup-macos"]

	hasOther := hasCPUs || hasMem || hasBaseLinux || hasBaseMacOS || hasClearSetup ||
		len(envTools) > 0 || len(rmTools) > 0 || len(setupLinux) > 0 || len(setupMacOS) > 0
	if !hasEnvFile && !hasOther {
		return nil
	}
	if hasEnvFile {
		if envFile == "" {
			if hasOther {
				return base.Usage("pass --env-file \"\" alone to clear env", "--env-file \"\" clears env and cannot be combined with other env flags")
			}
			p.Env = nil
			return nil
		}
		data, err := os.ReadFile(envFile)
		if err != nil {
			return base.Usage("pass a readable JSON file to --env-file", "cannot read --env-file %q: %v", envFile, err)
		}
		var loaded project.Env
		if err := json.Unmarshal(data, &loaded); err != nil {
			return base.Usage("pass valid JSON matching project.Env to --env-file", "invalid --env-file %q: %v", envFile, err)
		}
		p.Env = &loaded
	}
	if !hasOther {
		return nil
	}
	if p.Env == nil {
		p.Env = &project.Env{}
	}
	if hasCPUs {
		n, err := strconv.Atoi(cpusStr)
		if err != nil || n < 0 {
			return base.Usage("pass a non-negative integer to --cpus (0 resets)", "invalid --cpus %q", cpusStr)
		}
		p.Env.CPUs = n
	}
	if hasMem {
		p.Env.Memory = memStr
	}
	if hasBaseLinux {
		p.Env.Base.Linux = baseLinux
	}
	if hasBaseMacOS {
		p.Env.Base.MacOS = baseMacOS
	}
	if hasClearSetup {
		p.Env.Setup = project.EnvSetup{}
	}
	if len(setupLinux) > 0 {
		p.Env.Setup.Linux = append(p.Env.Setup.Linux, setupLinux...)
	}
	if len(setupMacOS) > 0 {
		p.Env.Setup.MacOS = append(p.Env.Setup.MacOS, setupMacOS...)
	}
	for _, k := range rmTools {
		delete(p.Env.Tools, k)
	}
	for _, raw := range envTools {
		k, v, ok := strings.Cut(raw, "=")
		if !ok || k == "" || v == "" {
			return base.Usage("write --env-tool <name>=<version>", "invalid --env-tool %q", raw)
		}
		if p.Env.Tools == nil {
			p.Env.Tools = map[string]string{}
		}
		p.Env.Tools[k] = v
	}
	if len(p.Env.Tools) == 0 {
		p.Env.Tools = nil
	}
	return nil
}

func applyGit(p *project.Project, flags map[string]string) error {
	if raw, ok := flags["--git-url"]; ok {
		if raw == "" {
			p.Git = nil
		} else if p.Git == nil {
			p.Git = &project.Git{URL: raw}
		} else {
			p.Git.URL = raw
		}
	}
	if branch, ok := flags["--git-branch"]; ok {
		if p.Git == nil {
			return base.Usage("pass --git-url <url>", "--git-branch needs a Git source")
		}
		p.Git.Branch = branch
	}
	return nil
}

func selfNodeName(stateDir string) string {
	if cfg, joined, err := mesh.LoadConfig(stateDir); err == nil && joined && cfg.Name != "" {
		return cfg.Name
	}
	return hosts.Local
}

func create(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		if err := project.ValidName(name); err != nil {
			return base.Result{}, nameError(err)
		}
		scope := c.Flags["--scope"]
		if scope == "" {
			return base.Result{}, base.Usage("pass --scope global or --scope local", "missing flag --scope")
		}
		dir, tool := c.Flags["--dir"], c.Flags["--tool"]
		if tool == "" {
			return base.Result{}, base.Usage("pass --tool <tool>", "missing --tool")
		}
		bindings, err := parseBindings(c.Lists["--secret"])
		if err != nil {
			return base.Result{}, err
		}
		nodeName := c.Flags["--node"]
		if scope == project.ScopeLocal && nodeName == "" {
			nodeName = selfNodeName(deps.StateDir)
		}
		var nodes []string
		if raw := c.Flags["--nodes"]; raw != "" {
			nodes = strings.Split(raw, ",")
		}
		p := project.Project{Name: name, Scope: scope, Dir: dir, Tool: tool, Config: c.Flags["--config"], Node: nodeName, Nodes: nodes, Bindings: bindings}
		if err := applyGit(&p, c.Flags); err != nil {
			return base.Result{}, err
		}
		if err := applyContainer(&p, c.Flags); err != nil {
			return base.Result{}, err
		}
		if err := project.Validate(p); err != nil {
			return base.Result{}, base.Usage("pass --scope global|local, --dir as an absolute path, ~ or ~/<folder>, --tool as a tool name, and valid container fields; --isolation is standard or vm", "%v", err)
		}
		var res session.ProjectPutResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "project.put", session.ProjectPutParams{Project: p, Create: true}, &res); err != nil {
			return base.Result{}, err
		}
		return saved(deps, p, res), nil
	}
}

func set(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		if err := project.ValidName(name); err != nil {
			return base.Result{}, nameError(err)
		}
		add, err := parseBindings(c.Lists["--secret"])
		if err != nil {
			return base.Result{}, err
		}
		drop := c.Lists["--no-secret"]
		dir, hasDir := c.Flags["--dir"]
		tool, hasTool := c.Flags["--tool"]
		config, hasConfig := c.Flags["--config"]
		workerMode, hasWorkers := c.Flags["--workers"]
		if hasWorkers {
			switch workerMode {
			case "inherit":
				workerMode = ""
			case "host", "container", "vm":
			default:
				return base.Result{}, base.Usage("pass host, container, vm or inherit", "invalid workers value %q", workerMode)
			}
		}
		changesContainer := false
		for _, f := range append([]string{"--no-container"}, containerFlagNames...) {
			if _, ok := c.Flags[f]; ok {
				changesContainer = true
			}
		}
		_, mount := c.Flags["--mount"]
		_, noMount := c.Flags["--no-mount"]
		if mount && noMount {
			return base.Result{}, base.Usage("pass one of them", "--mount and --no-mount exclude each other")
		}
		_, summary := c.Flags["--summary"]
		_, noSummary := c.Flags["--no-summary"]
		if summary && noSummary {
			return base.Result{}, base.Usage("pass one of them", "--summary and --no-summary exclude each other")
		}
		rawHosts, hasHosts := c.Flags["--hosts"]
		nodeVal, hasNode := c.Flags["--node"]
		scopeVal, hasScope := c.Flags["--scope"]
		nodesVal, hasNodes := c.Flags["--nodes"]
		if len(c.Flags) == 0 && len(c.Lists) == 0 {
			return base.Result{}, base.Usage("pass --scope, --nodes, --dir, --git-url, --git-branch, --tool, --config, --node, --secret, --no-secret, --workers, --mount, --no-mount, --summary, --no-summary, --service, --no-service, --hosts, an env flag or a container flag", "nothing to change in project %q", name)
		}
		var list session.ProjectLsResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "project.ls", session.ProjectLsParams{}, &list); err != nil {
			return base.Result{}, err
		}
		var p project.Project
		found := false
		for _, q := range list.Projects {
			if q.Name == name {
				p, found = q, true
			}
		}
		if !found {
			return base.Result{}, &base.Error{Message: fmt.Sprintf("no project %q on this node", name), Hint: "run: op project ls", Code: base.CodeNotFound}
		}
		if err := applyGit(&p, c.Flags); err != nil {
			return base.Result{}, err
		}
		if hasDir {
			p.Dir = dir
		}
		if hasTool {
			p.Tool = tool
		}
		if hasConfig {
			p.Config = config
		}
		if mount || noMount {
			p.Mount = mount
		}
		if summary || noSummary {
			p.NoSummary = noSummary
		}
		for _, s := range c.Lists["--no-service"] {
			i := slices.Index(p.Services, s)
			if i < 0 {
				return base.Result{}, base.Usage("run: op project show "+name+" --json", "project %q has no grant for service %q", name, s)
			}
			p.Services = slices.Delete(p.Services, i, i+1)
		}
		for _, s := range c.Lists["--service"] {
			if !slices.Contains(p.Services, s) {
				p.Services = append(p.Services, s)
			}
		}
		if hasHosts {
			if rawHosts == "" {
				p.AllowedHosts = nil
			} else {
				p.AllowedHosts = strings.Split(rawHosts, ",")
			}
		}
		if hasWorkers {
			switch {
			case !changesContainer && p.Host != "" && workerMode == "host":
				return base.Result{}, base.Usage("run op project set "+name+" --no-container first", "project %q runs in its container host and cannot set workers to host", name)
			case !changesContainer && p.Host != "" && workerMode != "":
				if err := migrateToWorkers(deps, &p, workerMode); err != nil {
					return base.Result{}, err
				}
			default:
				p.Workers = workerMode
			}
		}
		bound := append([]project.Binding(nil), p.Bindings...)
		for _, s := range drop {
			i := bindingIndex(bound, s)
			if i < 0 {
				return base.Result{}, base.Usage("run: op project show "+name, "project %q gives the tool no secret %q", name, s)
			}
			bound = append(bound[:i], bound[i+1:]...)
		}
		for _, b := range add {
			if i := bindingIndex(bound, b.Secret); i >= 0 {
				bound[i] = b
			} else {
				bound = append(bound, b)
			}
		}
		p.Bindings = bound
		if hasNode {
			if nodeVal == "" && p.Node != "" && len(p.Bindings) > 0 {
				return base.Result{}, base.Usage("remove bindings first with --no-secret, or recreate the project", "cannot clear --node on project %q while secrets are bound", name)
			}
			p.Node = nodeVal
		}
		if hasScope {
			p.Scope = scopeVal
		}
		if hasNodes {
			if nodesVal == "" {
				p.Nodes = nil
			} else {
				p.Nodes = strings.Split(nodesVal, ",")
			}
		}
		before, liveHost := p.EffectiveIsolation(), p.Host
		if err := applyContainer(&p, c.Flags); err != nil {
			return base.Result{}, err
		}
		if err := applyEnv(&p, c.Flags, c.Lists); err != nil {
			return base.Result{}, err
		}
		if err := project.Validate(p); err != nil {
			return base.Result{}, base.Usage("pass --dir as an absolute path, ~ or ~/<folder>, each secret and variable once, valid --hosts names (local or host name, no duplicates), and valid container fields; --isolation is standard or vm", "%v", err)
		}
		// After Validate: a bad value is exit 2 whatever the host state.
		if _, ok := c.Flags["--isolation"]; ok && p.EffectiveIsolation() != before {
			if err := refuseWithHost(deps, name, liveHost); err != nil {
				return base.Result{}, err
			}
		}
		var res session.ProjectPutResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "project.put", session.ProjectPutParams{Project: p}, &res); err != nil {
			return base.Result{}, err
		}
		return saved(deps, p, res), nil
	}
}

func migrateToWorkers(deps base.Deps, p *project.Project, mode string) error {
	if p.Isolation == project.IsolationVM && mode != "vm" {
		return base.Usage("use --workers vm", "project %q requires VM isolation", p.Name)
	}
	var unsupported []string
	if p.Adapter != "" {
		unsupported = append(unsupported, "adapter")
	}
	if p.ToolPath != "" {
		unsupported = append(unsupported, "tool path")
	}
	if p.Config != "" {
		unsupported = append(unsupported, "configuration")
	}
	if len(unsupported) > 0 {
		return base.Failed("remove the listed settings before migrating", "project %q cannot migrate to workers: unsupported %s", p.Name, strings.Join(unsupported, ", "))
	}
	if err := refuseWithHost(deps, p.Name, p.Host); err != nil {
		return err
	}
	p.Host, p.Mode, p.Isolation = "", "", ""
	p.Workers = mode
	return nil
}

func refuseWithHost(deps base.Deps, name, host string) error {
	if host == "" {
		return nil
	}
	f, err := hostenv.HostLoad(deps)
	if err != nil {
		return err
	}
	if _, ok := f.Find(host); !ok {
		return nil
	}
	return base.Failed("remove the host first: op container rm "+host, "project %q still has a host row for %q", name, host)
}

func bindingIndex(bs []project.Binding, secretName string) int {
	for i, b := range bs {
		if b.Secret == secretName {
			return i
		}
	}
	return -1
}

func refuseWithWorkers(deps base.Deps, name string) error {
	f, err := hostenv.HostLoad(deps)
	if err != nil {
		return err
	}
	var workers []string
	for _, h := range f.Hosts {
		if h.Kind == hosts.KindContainer && h.Container != nil && h.Container.Worker && h.Container.Project == name {
			workers = append(workers, h.Name)
		}
	}
	if len(workers) == 0 {
		return nil
	}
	return base.Failed("remove them first: op container rm "+workers[0], "project %q has worker hosts: %s", name, strings.Join(workers, ", "))
}

func rm(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		if err := project.ValidName(name); err != nil {
			return base.Result{}, nameError(err)
		}
		if err := refuseWithWorkers(deps, name); err != nil {
			return base.Result{}, err
		}
		var res session.ProjectRmResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "project.rm", session.ProjectRmParams{Name: name}, &res); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: fmt.Sprintf("removed %s\n", name), Data: projectRemoved{Node: hosts.Local, Removed: name}}, nil
	}
}

func lsNode(deps base.Deps, node, trace string) ([]project.Project, error) {
	var res session.ProjectLsResult
	if err := link.CallNode(deps, node, trace, "project.ls", session.ProjectLsParams{}, &res); err != nil {
		return nil, err
	}
	if res.Projects == nil {
		res.Projects = []project.Project{}
	}
	for i, p := range res.Projects {
		if p.Host != "" {
			res.Projects[i].Isolation = p.EffectiveIsolation()
		}
	}
	return res.Projects, nil
}

func envNames(p project.Project) string {
	if len(p.Bindings) == 0 {
		return "-"
	}
	names := make([]string, len(p.Bindings))
	for i, b := range p.Bindings {
		names[i] = b.Env
	}
	return strings.Join(names, ",")
}

// containerTag is "  mode@host" for a container project, else nothing; "  vm" follows for a VM project.
func containerTag(p project.Project) string {
	if p.Host == "" {
		return ""
	}
	tag := "  " + p.EffectiveMode() + "@" + p.Host
	if p.EffectiveIsolation() == project.IsolationVM {
		tag += "  vm"
	}
	return tag
}

func ls(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		node := hosts.Local
		if len(c.Args) > 0 && c.Args[0] != "" {
			node = c.Args[0]
		}
		list, err := lsNode(deps, node, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		var b strings.Builder
		for _, p := range list {
			fmt.Fprintf(&b, "%s  %s  %s  %s%s", p.Name, p.Dir, p.Tool, envNames(p), containerTag(p))
			if p.Scope == "" {
				b.WriteString("  scope: unset")
			} else {
				fmt.Fprintf(&b, "  scope: %s", p.Scope)
			}
			if p.Node != "" {
				fmt.Fprintf(&b, "  node: %s", p.Node)
			}
			if len(p.Nodes) > 0 {
				fmt.Fprintf(&b, "  nodes: %s", strings.Join(p.Nodes, ","))
			}
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s  (any folder)  (any tool)  -\n", project.Default)
		doc := projectListed{Node: node, Projects: list}
		doc.Default.Implicit = true
		return base.Result{Text: b.String(), Data: doc}, nil
	}
}

func show(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		node, name := hosts.Local, c.Args[0]
		if n, rest, ok := strings.Cut(name, "/"); ok {
			node, name = n, rest
		}
		if name == project.Default {
			return base.Result{Text: defaultNote + "\n", Data: projectShown{Node: node, Implicit: true}}, nil
		}
		list, err := lsNode(deps, node, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		for _, p := range list {
			if p.Name != name {
				continue
			}
			var b strings.Builder
			fmt.Fprintf(&b, "name: %s\n", p.Name)
			if p.Scope == "" {
				fmt.Fprintf(&b, "scope: unset (run: op project set %s --scope global|local)\n", p.Name)
			} else {
				fmt.Fprintf(&b, "scope: %s\n", p.Scope)
			}
			if p.Dir != "" {
				fmt.Fprintf(&b, "dir: %s\n", p.Dir)
			}
			fmt.Fprintf(&b, "tool: %s\n", p.Tool)
			if p.Node != "" {
				fmt.Fprintf(&b, "node: %s\n", p.Node)
			}
			if len(p.Nodes) > 0 {
				fmt.Fprintf(&b, "nodes: %s\n", strings.Join(p.Nodes, ", "))
			}
			if p.Git != nil {
				source := p.Git.URL
				if p.Git.Branch != "" {
					source += "#" + p.Git.Branch
				}
				fmt.Fprintf(&b, "source: %s\n", source)
			}
			workerMode := p.Workers
			if workerMode == "" {
				workerMode = "inherit"
			}
			fmt.Fprintf(&b, "workers: %s\n", workerMode)
			if len(p.AllowedHosts) > 0 {
				fmt.Fprintf(&b, "allowed hosts: %s\n", strings.Join(p.AllowedHosts, ", "))
			}
			if p.NoSummary {
				b.WriteString("summary: off\n")
			}
			var envHash string
			if p.Env != nil {
				envHash = p.Env.Hash()
				eff := p.Env.WithDefaults()
				fmt.Fprintf(&b, "env hash: %s\n", envHash)
				fmt.Fprintf(&b, "env cpus: %d  memory: %s\n", eff.CPUs, eff.Memory)
				fmt.Fprintf(&b, "env base: linux=%s  macos=%s\n", eff.Base.Linux, eff.Base.MacOS)
				if len(p.Env.Tools) > 0 {
					keys := make([]string, 0, len(p.Env.Tools))
					for k := range p.Env.Tools {
						keys = append(keys, k)
					}
					slices.Sort(keys)
					parts := make([]string, 0, len(keys))
					for _, k := range keys {
						parts = append(parts, k+"="+p.Env.Tools[k])
					}
					fmt.Fprintf(&b, "env tools: %s\n", strings.Join(parts, ", "))
				}
				if len(p.Env.Setup.Linux) > 0 {
					fmt.Fprintf(&b, "env setup.linux: %s\n", strings.Join(p.Env.Setup.Linux, " && "))
				}
				if len(p.Env.Setup.MacOS) > 0 {
					fmt.Fprintf(&b, "env setup.macos: %s\n", strings.Join(p.Env.Setup.MacOS, " && "))
				}
			}
			if p.Config != "" {
				fmt.Fprintf(&b, "config: %s\n", p.Config)
			}
			for _, cfg := range p.Configs {
				fmt.Fprintf(&b, "configs: %s", cfg.Name)
				if cfg.Model != "" {
					fmt.Fprintf(&b, "  model %s", cfg.Model)
				}
				if len(cfg.Args) > 0 {
					fmt.Fprintf(&b, "  args %s", strings.Join(cfg.Args, " "))
				}
				if len(cfg.Env) > 0 {
					fmt.Fprintf(&b, "  env %s", strings.Join(cfg.Env, " "))
				}
				for _, sec := range cfg.Secrets {
					fmt.Fprintf(&b, "  secret %s=env:%s", sec.Secret, sec.Env)
				}
				b.WriteByte('\n')
			}
			if p.Host != "" {
				fmt.Fprintf(&b, "mode: %s  host: %s\n", p.EffectiveMode(), p.Host)
				fmt.Fprintf(&b, "isolation: %s\n", p.EffectiveIsolation())
				for _, f := range []struct{ k, v string }{{"adapter", p.Adapter}, {"tool path", p.ToolPath}} {
					if f.v != "" {
						fmt.Fprintf(&b, "%s: %s\n", f.k, f.v)
					}
				}
			}
			if len(p.Bindings) == 0 {
				b.WriteString("secrets: none\n")
			}
			for _, bd := range p.Bindings {
				fmt.Fprintf(&b, "secret: %s -> env:%s\n", bd.Secret, bd.Env)
			}
			return base.Result{Text: b.String(), Data: projectShown{Node: node, Project: &p, EnvHash: envHash}}, nil
		}
		return base.Result{}, &base.Error{Message: fmt.Sprintf("no project %q on node %s", name, node), Hint: "run: op project ls " + node, Code: base.CodeNotFound}
	}
}
