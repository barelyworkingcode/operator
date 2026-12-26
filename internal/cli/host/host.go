package host

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/hostjoin"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/vault"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/container"

	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"barelyworkingcode/operator/internal/hosts"
)

type hostChange struct {
	Host    string `json:"host"`
	State   string `json:"state"`
	Changed bool   `json:"changed"`
}

// hostStopped adds the sessions a node.down ended; zero is left out.
type hostStopped struct {
	hostChange
	SessionsStopped int `json:"sessions_stopped,omitempty"`
}

type hostDestroyed struct {
	Container     *string `json:"container"`
	Volume        *string `json:"volume"`
	NodeVolume    *string `json:"node_volume,omitempty"`
	Device        *string `json:"device,omitempty"`
	NodeLeft      *bool   `json:"node_left,omitempty"`
	RegistryEntry bool    `json:"registry_entry"`
}

type hostKept struct {
	Device       *string `json:"device,omitempty"`
	DeviceReason string  `json:"device_reason,omitempty"`
	Volume       *string `json:"volume"`
	NodeVolume   *string `json:"node_volume,omitempty"`
}

// hostUpped adds the tailnet to hostChange; a host with no node of its own has none.
type hostUpped struct {
	hostChange
	Tailnet *hostjoin.HostTailnet `json:"tailnet,omitempty"`
}

type hostGone struct {
	Host      string        `json:"host"`
	Destroyed hostDestroyed `json:"destroyed"`
	Kept      hostKept      `json:"kept"`
	// SessionsStopped is what node.down ended before an ephemeral host was destroyed; zero is left out.
	SessionsStopped int `json:"sessions_stopped,omitempty"`
}

type hostAdded struct {
	Host         hosts.Host `json:"host"`
	VolumeReused bool       `json:"volume_reused"`
}

type hostShow struct {
	Name      string        `json:"name"`
	Kind      string        `json:"kind"`
	State     string        `json:"state"`
	Image     string        `json:"image"`
	Lifetime  string        `json:"lifetime"`
	Runtime   string        `json:"runtime"`
	Isolation string        `json:"isolation"`
	Volume    *string       `json:"volume"`
	CPUs      int           `json:"cpus"`
	Memory    string        `json:"memory"`
	Mounts    []hosts.Mount `json:"mounts"`
	Writable  []string      `json:"writable"`
	// NotApplied names the spec fields the host's engine cannot honour; Docker honours all of them.
	NotApplied []string `json:"not_applied,omitempty"`

	Secrets []hosts.SecretBinding `json:"secrets"`
}

func Verb(deps base.Deps) base.Verb {
	nameArg := base.Arg{Name: "name", Summary: "the host name", Required: true}
	return base.Verb{
		Name:    "container",
		Summary: "make, start, stop, show and remove the containers op runs workers in",
		Usage:   "op container <add|up|down|rm|show|ls|set|shell> ...",
		Subs: []base.Verb{
			{
				Name:    "add",
				Summary: "make a stopped container host, or register a node on the tailnet",
				Usage:   "op container add container <name> [--image <ref>] [--cpus <n>] [--memory <size>] [--mount " + hostenv.MountForm + "]... [--ephemeral] [--json] | op container add node <name> [--json]",
				Args: []base.Arg{
					{Name: "kind", Summary: "the host kind: container or node", Required: true},
					nameArg,
				},
				Flags: []base.Flag{
					{Name: "--image", Value: "ref", Summary: "the image to run; default: the engine's own"},
					{Name: "--cpus", Value: "n", Summary: "CPUs of the container; default 4"},
					{Name: "--memory", Value: "size", Summary: "memory of the container, e.g. 2g; default 2g"},
					{Name: "--mount", Value: hostenv.MountForm, Summary: "add a mount; the mode is required; repeatable", Repeat: true},
					{Name: "--ephemeral", Summary: "no /work volume; container down destroys the container"},
				},
				Handler: hostAdd(deps),
			},
			{
				Name:    "up",
				Summary: "start a host's container",
				Usage:   "op container up <name> [--json]",
				Args:    []base.Arg{nameArg},
				Handler: onNodes(deps, "up", hostUp(deps)),
			},
			{
				Name:    "down",
				Summary: "stop a persistent host; destroy an ephemeral host",
				Usage:   "op container down <name> [--json]",
				Args:    []base.Arg{nameArg},
				Handler: onNodes(deps, "down", hostDown(deps)),
			},
			{
				Name:    "rm",
				Summary: "remove a host; a node host is only forgotten; keep container volumes",
				Usage:   "op container rm <name> [--destroy] [--yes] [--json]",
				Args:    []base.Arg{nameArg},
				Flags: []base.Flag{
					{Name: "--destroy", Summary: "also remove the volumes and delete the host's tailnet device"},
					{Name: "--yes", Summary: "with --destroy, remove without asking"},
				},
				Handler: onNodes(deps, "rm", hostRm(deps)),
			},
			{
				Name:    "show",
				Summary: "show a host, its mounts and its writable paths",
				Usage:   "op container show <name> [--json]",
				Args:    []base.Arg{nameArg},
				Handler: onNodes(deps, "show", hostShowHandler(deps)),
			},
			{
				Name:    "ls",
				Summary: "list the container hosts; on the chief node, those of every node",
				Usage:   "op container ls [--json]",
				Handler: hostLs(deps),
			},
			hostSetTailnetVerb(deps, hostSetVerb(deps)),
			hostShellVerb(deps),
		},
	}
}

func hostUp(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		ctx := context.Background()
		file, err := hostenv.HostSetupFor(deps, ctx, name)
		if err != nil {
			return base.Result{}, err
		}
		h, err := hostenv.HostFind(file, name, "up")
		if err != nil {
			return base.Result{}, err
		}
		rt, err := hostenv.HostRuntime(deps, h)
		if err != nil {
			return base.Result{}, err
		}
		state, err := hostenv.HostState(ctx, rt, name)
		if err != nil {
			return base.Result{}, err
		}
		switch state {
		case "missing":
			return base.Result{}, hostenv.MissingContainer(name)
		case "running":
			return base.Result{Text: fmt.Sprintf("host %s is already running\n", name), Data: hostChange{name, "running", false}}, nil
		}
		if err := rt.Start(ctx, name); err != nil {
			return base.Result{}, hostenv.HostRuntimeError(rt, err)
		}
		if h.Container.NodeVolume != "" {
			if err := hostenv.HostOwnNode(ctx, rt, name); err != nil {
				return base.Result{}, err
			}
		}
		text := fmt.Sprintf("host %s is running\n", name)
		doc := hostUpped{hostChange: hostChange{name, "running", true}}
		if h.Container.Project != "" {
			return base.Result{Text: text + "project host: no tailnet, no held secrets\n", Data: doc}, nil
		}
		if h.Container.NodeMain {
			conn, release, err := hostenv.HostConnect(ctx, deps, h, c.Trace)
			if err != nil {
				return base.Result{}, err
			}
			defer release()
			defer conn.Close()
			tn, err := hostjoin.HostJoinTailnet(ctx, deps, h, true, c.Trace, conn)
			if err != nil {
				return base.Result{}, err
			}
			text += tn.Text()
			doc.Tailnet = &tn
		}
		return base.Result{Text: text, Data: doc}, nil
	}
}

func sessionNoun(n int) string {
	if n == 1 {
		return "session"
	}
	return "sessions"
}

func hostDown(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		ctx := context.Background()
		file, err := hostenv.HostSetupFor(deps, ctx, name)
		if err != nil {
			return base.Result{}, err
		}
		h, err := hostenv.HostFind(file, name, "down")
		if err != nil {
			return base.Result{}, err
		}
		rt, err := hostenv.HostRuntime(deps, h)
		if err != nil {
			return base.Result{}, err
		}
		if h.Container.Lifetime == hosts.Ephemeral {
			// node.down first, as for a persistent host, so an ephemeral node logs out of the
			// tailnet before the container is stopped and does not depend on SIGTERM timing.
			stopped := 0
			if h.Container.NodeMain {
				if st, err := hostenv.HostState(ctx, rt, name); err == nil && st == "running" {
					stopped = hostenv.HostNodeDown(ctx, deps, h, "container down", c.Trace)
				}
			}
			res, err := hostRemove(deps, ctx, h, false, "down")
			if err == nil && stopped > 0 {
				gone := res.Data.(hostGone)
				gone.SessionsStopped = stopped
				res.Data = gone
				res.Text = fmt.Sprintf("node stopped, %d %s ended\n", stopped, sessionNoun(stopped)) + res.Text
			}
			return res, err
		}
		state, err := hostenv.HostState(ctx, rt, name)
		if err != nil {
			return base.Result{}, err
		}
		switch state {
		case "missing":
			return base.Result{}, hostenv.MissingContainer(name)
		case "stopped":
			return base.Result{Text: fmt.Sprintf("host %s is already stopped\n", name), Data: hostChange{name, "stopped", false}}, nil
		}
		stopped := 0
		if h.Container.NodeMain {
			stopped = hostenv.HostNodeDown(ctx, deps, h, "container down", c.Trace)
			// node.down ends the main process, so the container may be stopped already.
			if state, err = hostenv.HostState(ctx, rt, name); err != nil {
				return base.Result{}, err
			}
		}
		if state == "running" {
			if err := rt.Stop(ctx, name); err != nil {
				return base.Result{}, hostenv.HostRuntimeError(rt, err)
			}
		}
		text := fmt.Sprintf("host %s is stopped\n", name)
		if stopped > 0 {
			text += fmt.Sprintf("node stopped, %d %s ended\n", stopped, sessionNoun(stopped))
		}
		return base.Result{Text: text, Data: hostStopped{hostChange{name, "stopped", true}, stopped}}, nil
	}
}

func hostShowHandler(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		ctx := context.Background()
		file, err := hostenv.HostSetupFor(deps, ctx, name)
		if err != nil {
			return base.Result{}, err
		}
		h, ok := file.Find(name)
		if !ok {
			return base.Result{}, hostenv.HostNotFound(name)
		}
		if h.Kind == hosts.KindNode {
			return hostShowNode(deps, ctx, c, h)
		}
		if h.Kind == hosts.KindLocal {
			doc := hostShow{Name: h.Name, Kind: h.Kind, State: "up", Secrets: vault.OrEmpty(h.Secrets)}
			return base.Result{Text: hostShowText(doc), Data: map[string]any{"name": doc.Name, "kind": doc.Kind, "state": doc.State, "secrets": doc.Secrets}}, nil
		}
		rt, err := hostenv.HostRuntime(deps, h)
		if err != nil {
			return base.Result{}, err
		}
		state, err := hostenv.HostState(ctx, rt, name)
		if err != nil {
			return base.Result{}, err
		}
		cc := h.Container
		doc := hostShow{
			Name: h.Name, Kind: h.Kind, State: state,
			Image: cc.Image, Lifetime: cc.Lifetime, Runtime: cc.RuntimeName(), Isolation: hostenv.IsolationName(rt), CPUs: cc.CPUs, Memory: cc.Memory,
			Mounts: cc.Mounts, Writable: []string{}, Secrets: vault.OrEmpty(h.Secrets),
		}
		if cc.Volume != "" {
			doc.Volume = &cc.Volume
		}
		doc.Mounts = make([]hosts.Mount, 0, len(cc.Mounts))
		for _, m := range cc.Mounts {
			if m.FromHost() {
				m.Origin = hosts.OriginHost
			}
			doc.Mounts = append(doc.Mounts, m)
		}
		for _, m := range cc.Mounts {
			if m.Mode == "rw" {
				doc.Writable = append(doc.Writable, m.Target)
			}
		}
		doc.NotApplied = notApplied(rt.Capabilities(), cc)
		return base.Result{Text: hostShowText(doc), Data: doc}, nil
	}
}

// notApplied lists the fields of the host's create spec that caps says the engine ignores.
// A project host is the one made with the hardening limits.
func notApplied(caps container.Capabilities, cc *hosts.Container) []string {
	var out []string
	if cc.Project != "" && !caps.PidsLimit {
		out = append(out, "pids_limit")
	}
	if cc.Project != "" && !caps.NoNewPrivs {
		out = append(out, "no_new_privs")
	}
	return out
}

func hostShowText(d hostShow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name: %s\nkind: %s\nstate: %s\n", d.Name, d.Kind, d.State)
	if d.Kind == hosts.KindLocal {
		return b.String() + vault.SecretLines(d.Secrets)
	}
	cpus, memory, volume := "default", "default", "none"
	if d.CPUs > 0 {
		cpus = strconv.Itoa(d.CPUs)
	}
	if d.Memory != "" {
		memory = d.Memory
	}
	if d.Volume != nil {
		volume = *d.Volume
	}
	fmt.Fprintf(&b, "image: %s\nlifetime: %s\nisolation: %s\nvolume: %s\ncpus: %s\nmemory: %s\n",
		d.Image, d.Lifetime, d.Isolation, volume, cpus, memory)
	for _, m := range d.Mounts {
		fmt.Fprintf(&b, "mount: %s:%s:%s  origin: %s\n", m.Source, m.Target, m.Mode, m.Origin)
	}
	if len(d.Writable) == 0 {
		b.WriteString("writable: none\n")
	}
	for _, w := range d.Writable {
		fmt.Fprintf(&b, "writable: %s\n", w)
	}
	if len(d.NotApplied) > 0 {
		fmt.Fprintf(&b, "not applied: %s\n", strings.Join(d.NotApplied, ", "))
	}
	return b.String() + vault.SecretLines(d.Secrets)
}

// onNodes is show, up, down or rm on the chief node for a name its own hosts.json lacks: each node row is asked,
// and a name no node holds goes to the local handler, which answers as it always has.
func onNodes(deps base.Deps, verb string, local func(base.Call) (base.Result, error)) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		if hosts.ValidName(name) != nil || !link.OnChiefNode(deps, c.Trace) {
			return local(c)
		}
		if file, err := hostenv.HostLoad(deps); err != nil {
			return local(c)
		} else if _, ok := file.Find(name); ok {
			return local(c)
		}
		_, destroy := c.Flags["--destroy"]
		nodeLines := func(r runResult) string {
			return r.Node + ": " + strings.ReplaceAll(strings.TrimSuffix(r.Text, "\n"), "\n", "\n"+r.Node+": ")
		}
		if verb == "rm" && destroy {
			if err := base.Confirm(deps, c, "container rm --destroy", "remove host "+name+" and its volumes on every node that holds it for good?",
				"pass --yes to confirm: op container rm "+name+" --destroy --yes"); err != nil {
				return base.Result{}, err
			}
			// The root chief and a topic's PM first remove a worker row of that name with no ask; each node checks the row.
			if chief, topic := workerDestroyer(deps, c); chief || topic != "" {
				rs, err := runOnNodes(deps, c.Trace, runParams{Verb: verb, Name: name, Destroy: true, Worker: true})
				if err != nil {
					return base.Result{}, err
				}
				if slices.ContainsFunc(rs, func(r runResult) bool { return r.State == runOK }) {
					return nodesResult(rs, nodeLines), nil
				}
			}
			if err := link.AllowSensitive(deps, c, "op container rm "+name+" --destroy"); err != nil {
				return base.Result{}, err
			}
			// The owner answered once; the local fallback must not ask again.
			local = hostRmWith(deps, false)
			c.Flags = maps.Clone(c.Flags)
			c.Flags["--yes"] = ""
		}
		rs, err := runOnNodes(deps, c.Trace, runParams{Verb: verb, Name: name, Destroy: destroy})
		if err != nil {
			return base.Result{}, err
		}
		if !slices.ContainsFunc(rs, func(r runResult) bool { return r.State == runOK || r.State == runFailed }) {
			return local(c)
		}
		return nodesResult(rs, nodeLines), nil
	}
}

func hostLs(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if !link.OnChiefNode(deps, c.Trace) {
			res, err := NewRunService(deps).ls()
			if err != nil {
				return res, err
			}
			res.Text = lsLines(hosts.Local, res.Data.(lsDocument))
			return res, nil
		}
		rs, err := runOnNodes(deps, c.Trace, runParams{Verb: "ls"})
		if err != nil {
			return base.Result{}, err
		}
		res := nodesResult(rs, func(r runResult) string {
			var doc lsDocument
			_ = json.Unmarshal(r.Result, &doc)
			return strings.TrimSuffix(lsLines(r.Node, doc), "\n")
		})
		if len(rs) > 0 && !slices.ContainsFunc(rs, func(r runResult) bool { return r.State == runOK || r.State == runFailed }) {
			res.Text += "no container node answered\n"
			res.Exit = base.CodeFailed
		}
		return res, nil
	}
}

func lsLines(node string, doc lsDocument) string {
	var b strings.Builder
	for _, h := range doc.Hosts {
		fmt.Fprintf(&b, "%s  %s\n", node, h.Name)
	}
	return b.String()
}

// UpOnNodes starts host name on the node that holds it and sends that node alone a join key; false when none did.
func UpOnNodes(deps base.Deps, trace, name string) (bool, error) {
	rs, err := runOnNodes(deps, trace, runParams{Verb: "up", Name: name})
	i := slices.IndexFunc(rs, func(r runResult) bool { return r.State == runOK })
	if err != nil || i < 0 {
		return false, err
	}
	key, ok, err := vault.WorkerJoinKey(context.Background(), deps)
	if err != nil || !ok {
		return err == nil, err
	}
	var r runResult
	if err = link.CallNode(deps, rs[i].Node, trace, "container.run", runParams{Verb: "up", Name: name, TailnetKey: key}, &r); err == nil && r.State != runOK {
		err = base.Failed("run: op container show "+name, "%s: %s", rs[i].Node, r.Reason)
	}
	return err == nil, err
}

// runOnNodes calls container.run on each node row; a node that refuses the caller ends the run with exit 13.
func runOnNodes(deps base.Deps, trace string, p runParams) ([]runResult, error) {
	legs, err := link.EachNode(context.Background(), deps, trace, func(ctx context.Context, conn *client.Conn) (runResult, error) {
		var r runResult
		if err := conn.Call(ctx, "container.run", p, &r); err != nil {
			return r, fmt.Errorf("container.run: %w", err)
		}
		return r, nil
	})
	out := make([]runResult, 0, len(legs))
	for _, leg := range legs {
		r := leg.Value
		switch {
		case leg.Offline:
			r = runResult{State: runSkipped, Reason: "offline"}
		case leg.Err != nil:
			r = runResult{State: runFailed, Reason: leg.Err.Error()}
		}
		r.Node = leg.Node
		out = append(out, r)
	}
	return out, err
}

// nodesResult prints the nodes that answered through ok, the skipped and failed
// ones as one line each, and exits 1 when any failed.
func nodesResult(rs []runResult, ok func(runResult) string) base.Result {
	var b strings.Builder
	exit := 0
	for _, r := range rs {
		switch r.State {
		case runOK:
			if s := ok(r); s != "" {
				b.WriteString(s + "\n")
			}
		case runSkipped:
			fmt.Fprintf(&b, "%s skipped (%s)\n", r.Node, r.Reason)
		case runFailed:
			fmt.Fprintf(&b, "%s failed: %s\n", r.Node, r.Reason)
			exit = base.CodeFailed
		}
	}
	return base.Result{Text: b.String(), Data: map[string][]runResult{"nodes": rs}, Exit: exit}
}
