package host

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/ls"
	"barelyworkingcode/operator/internal/cli/vault"

	"context"
	"fmt"
	"strings"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/workers"
)

type hostNodeAdded struct {
	Host hosts.Host `json:"host"`
}

type hostNodeShow struct {
	Name      string                `json:"name"`
	Kind      string                `json:"kind"`
	State     string                `json:"state"`
	Tailnet   *ls.Tailnet           `json:"tailnet"`
	Node      hosts.Node            `json:"node"`
	Secrets   []hosts.SecretBinding `json:"secrets"`
	Isolation *hosts.Isolation      `json:"isolation,omitempty"`
}

// hostAddNode registers a machine that is online on the tailnet. op reaches it there and nowhere else.
func hostAddNode(deps base.Deps, c base.Call) (base.Result, error) {
	name := c.Args[1]
	if err := hosts.ValidName(name); err != nil {
		return base.Result{}, base.Usage("run: op help container add", "%v", err)
	}
	for _, f := range []string{"--template", "--ephemeral"} {
		if _, ok := c.Flags[f]; ok {
			return base.Result{}, base.Usage("run: op help container add", "%s applies to the kind container", f)
		}
	}
	if len(c.Lists["--mount"]) > 0 {
		return base.Result{}, base.Usage("run: op help container add", "--mount applies to the kind container")
	}
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return base.Result{}, err
	}
	if _, taken := file.Find(name); taken || name == hosts.Local {
		return base.Result{}, &base.Error{
			Message: fmt.Sprintf("host %q: %v", name, hosts.ErrExists),
			Hint:    "pick another name, or run: op container show " + name, Code: base.CodeExists,
		}
	}
	if _, joined, err := mesh.LoadConfig(deps.StateDir); err != nil || !joined {
		return base.Result{}, base.Failed("run: op node join", "this machine has not joined a tailnet")
	}
	conn, err := link.ConnectPeerNamed(context.Background(), deps, name, c.Trace)
	if err != nil {
		return base.Result{}, err
	}
	defer conn.Close()
	hello := conn.Hello
	entry := hosts.Host{Name: name, Kind: hosts.KindNode, Node: &hosts.Node{Tailnet: &hosts.Tailnet{Name: name}, OS: hello.OS}}
	if err := hosts.Add(deps.StateDir, entry); err != nil {
		return base.Result{}, base.Failed("check that "+deps.StateDir+" is writable, then run the command again",
			"cannot record host %q: %v", name, err)
	}
	text := fmt.Sprintf("host %s added: node on the tailnet (%s/%s)\n", name, hello.OS, hello.Arch)
	return base.Result{Text: text, Data: hostNodeAdded{Host: entry}}, nil
}

func hostShowNode(deps base.Deps, ctx context.Context, c base.Call, h hosts.Host) (base.Result, error) {
	// The row and the tailnet answer come from the code op node ls runs, so the two commands cannot disagree.
	peers := ls.Doc{Hosts: []ls.Host{ls.NodeRow(h)}}
	if err := ls.AddPeers(ctx, deps, c.Trace, []hosts.Host{h}, &peers); err != nil {
		return base.Result{}, err
	}
	row := peers.Hosts[0]
	doc := hostNodeShow{Name: h.Name, Kind: h.Kind, State: row.State, Tailnet: row.Tailnet, Secrets: vault.OrEmpty(h.Secrets), Isolation: h.Isolation}
	if h.Node != nil {
		doc.Node = *h.Node
	}
	var b strings.Builder
	fmt.Fprintf(&b, "name: %s\nkind: %s\nstate: %s\n", doc.Name, doc.Kind, doc.State)
	fmt.Fprintf(&b, "tailnet: %s\n", row.Tailnet.Name)
	if doc.Node.OS != "" {
		fmt.Fprintf(&b, "os: %s\n", doc.Node.OS)
	}
	if h.Isolation != nil {
		b.WriteString(IsolationText(*h.Isolation))
	}
	return base.Result{Text: b.String() + vault.SecretLines(doc.Secrets), Data: doc}, nil
}

// hostRmNode forgets a node host. The machine and its tailnet device are not touched.
func hostRmNode(deps base.Deps, c base.Call, h hosts.Host) (base.Result, error) {
	if _, ok := c.Flags["--destroy"]; ok {
		return base.Result{}, base.Usage("run: op container rm "+h.Name, "host %q is a node: --destroy does not apply, op did not make it", h.Name)
	}
	if err := hosts.Remove(deps.StateDir, h.Name); err != nil {
		return base.Result{}, base.Failed("check that "+hosts.Path(deps.StateDir)+" is writable, then run: op container rm "+h.Name,
			"cannot remove the entry for host %q: %v", h.Name, err)
	}
	text := fmt.Sprintf("removed host %s\nthe op on %s was left in place\n", h.Name, h.Name)
	return base.Result{Text: text, Data: hostGone{Host: h.Name, Destroyed: hostDestroyed{RegistryEntry: true}}}, nil
}

// NodeAddVerb is `op node add`: hostAddNode with kind node.
func NodeAddVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "add",
		Summary: "register a machine that is online on the tailnet as a node host",
		Usage:   "op node add <name> [--json]",
		Args:    []base.Arg{{Name: "name", Summary: "the machine's name on the tailnet", Required: true}},
		Handler: func(c base.Call) (base.Result, error) {
			c.Args = []string{hosts.KindNode, c.Args[0]}
			return hostAddNode(deps, c)
		},
	}
}

// NodeRmVerb is `op node rm`: kind check, then hostRmNode.
func NodeRmVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "rm",
		Summary: "forget a node host; the machine is not touched",
		Usage:   "op node rm <name> [--json]",
		Args:    []base.Arg{{Name: "name", Summary: "the node host", Required: true}},
		Handler: func(c base.Call) (base.Result, error) {
			h, err := nodeRow(deps, c.Args[0], "rm")
			if err != nil {
				return base.Result{}, err
			}
			return hostRmNode(deps, c, h)
		},
	}
}

// NodeShow runs `op container show` after the kind check.
func NodeShow(deps base.Deps) func(base.Call) (base.Result, error) {
	show := hostShowHandler(deps)
	return func(c base.Call) (base.Result, error) {
		if _, err := nodeRow(deps, c.Args[0], "show"); err != nil {
			return base.Result{}, err
		}
		return show(c)
	}
}

// NodeSet runs `op container set` (with --tailnet-name) after the kind check.
func NodeSet(deps base.Deps) func(base.Call) (base.Result, error) {
	set := hostSetTailnetVerb(deps, hostSetVerb(deps)).Handler
	return func(c base.Call) (base.Result, error) {
		_, iso := c.Flags["--isolation"]
		_, offers := c.Flags["--offers"]
		if _, nested := c.Flags["--nested"]; iso || offers || nested {
			return setIsolation(deps, c)
		}
		if _, err := nodeRow(deps, c.Args[0], "set"); err != nil {
			return base.Result{}, err
		}
		return set(c)
	}
}

// NodeSetFlags are the flags of op container set.
var NodeSetFlags = append(hostSetTailnetVerb(base.Deps{}, hostSetVerb(base.Deps{})).Flags, NodeIsolationFlags...)

func nodeRow(deps base.Deps, name, verb string) (hosts.Host, error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return hosts.Host{}, err
	}
	h, ok := file.Find(name)
	if !ok {
		err := hostenv.HostNotFound(name)
		if verb == "rm" {
			err.Hint = "run: op node ls; a tailnet device with no host entry goes with: op container rm " + name + " --destroy"
		}
		return hosts.Host{}, err
	}
	if h.Kind != hosts.KindNode {
		return hosts.Host{}, base.Usage("run: op container "+verb+" "+name, "host %q is a %s host, not a node", name, h.Kind)
	}
	return h, nil
}

// NodeIsolationFlags are the flags of op node set that record a node's isolation.
var NodeIsolationFlags = []base.Flag{
	{Name: "--isolation", Value: "host|container|vm", Summary: "the node's minimum isolation: every start runs at least at this level"},
	{Name: "--offers", Value: "container=<engine>,vm=<engine>|none", Summary: "the engine for each level the node offers; none offers no containers"},
	{Name: "--nested", Value: "on|off", Summary: "enable nested virtualization for cloudhv VMs (default off)"},
}

// setIsolation records the minimum and the engines of a node host or local, on the chief. The words are
// checked here, and each engine must give the level it is named for, so a node never holds a record that
// would run a container as a VM. An engine the node's OS cannot run fails at its start, exit 5.
func setIsolation(deps base.Deps, c base.Call) (base.Result, error) {
	name := c.Args[0]
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return base.Result{}, err
	}
	h, ok := file.Find(name)
	if !ok {
		return base.Result{}, hostenv.HostNotFound(name)
	}
	if h.Kind != hosts.KindLocal && h.Kind != hosts.KindNode {
		return base.Result{}, base.Usage("run: op container show "+name, "host %q is not a node: --isolation, --offers and --nested do not apply", name)
	}
	if _, tn := c.Flags["--tailnet-name"]; tn || len(c.Lists["--secret"])+len(c.Lists["--no-secret"]) > 0 {
		return base.Result{}, base.Usage("run: op help node set", "--secret, --no-secret and --tailnet-name cannot be combined with --isolation, --offers or --nested")
	}
	iso := hosts.Isolation{Offers: map[string]string{}}
	if h.Isolation != nil {
		iso = *h.Isolation
	}
	if v, ok := c.Flags["--isolation"]; ok {
		iso.Minimum = v
	}
	if v, ok := c.Flags["--offers"]; ok {
		iso.Offers = map[string]string{}
		for _, w := range strings.Split(v, ",") {
			level, engine, ok := strings.Cut(w, "=")
			if !ok && v != "none" {
				return base.Result{}, base.Usage("run: op help node set", "--offers %q is not <level>=<engine>,... or none", v)
			}
			if ok {
				iso.Offers[level] = engine
			}
		}
	}
	if v, ok := c.Flags["--nested"]; ok {
		if v != "on" && v != "off" {
			return base.Result{}, base.Usage("run: op help node set", "--nested must be on or off")
		}
		iso.Nested = v == "on"
	}
	usage := "run: op node set " + name + " --isolation <mode> --offers container=docker,vm=cloudhv"
	if err := iso.Validate(name); err != nil {
		return base.Result{}, base.Usage(usage, "%v", err)
	}
	for level, engine := range iso.Offers {
		rt, err := deps.Runtimes(engine)
		if err != nil {
			return base.Result{}, base.Usage(usage, "%v", err)
		}
		if vm := rt.Capabilities().Isolation == container.IsolationVM; vm != (level == string(workers.VM)) {
			return base.Result{}, base.Usage(usage, "engine %s does not give %s isolation", engine, level)
		}
	}
	if h.Isolation != nil && workers.Mode(h.Isolation.Minimum).Stronger(workers.Mode(iso.Minimum)) {
		if err := link.AllowSensitive(deps, c, "op node set "+name+" --isolation "+iso.Minimum); err != nil {
			return base.Result{}, err
		}
	}
	if err := hosts.SetIsolation(deps.StateDir, name, iso); err != nil {
		return base.Result{}, base.Failed("fix "+hosts.Path(deps.StateDir)+", then run the command again", "%v", err)
	}
	// The node would take the row at its next pull; the nudge makes that now. An unreachable node takes it later.
	if name != hosts.Local {
		_ = link.CallLocal(deps, c, "config.nudge", map[string]any{"node": h.TailnetName(), "wait": true}, new(any))
	}
	return base.Result{Text: IsolationText(iso), Data: iso}, nil
}

// IsolationText is a record as op node show prints it.
func IsolationText(iso hosts.Isolation) string {
	var parts []string
	for _, level := range []string{"container", "vm"} {
		if e := iso.Offers[level]; e != "" {
			parts = append(parts, level+"="+e)
		}
	}
	if len(parts) == 0 {
		parts = []string{"none"}
	}
	out := "isolation: " + iso.Minimum + "\noffers: " + strings.Join(parts, ", ") + "\n"
	if iso.Nested {
		out += "nested: on\n"
	}
	return out
}
