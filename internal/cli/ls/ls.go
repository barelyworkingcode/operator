package ls

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/fleet"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/sweep"
	"barelyworkingcode/operator/internal/workers"
)

type lsUsage struct {
	CPUs             int     `json:"cpus"`
	MemoryLimitBytes int64   `json:"memory_limit_bytes"`
	MemoryUsedBytes  int64   `json:"memory_used_bytes"`
	CPUUsedSeconds   float64 `json:"cpu_used_seconds"`
}

type Host struct {
	Name           string          `json:"name"`
	Kind           string          `json:"kind"`
	NodeKind       string          `json:"node_kind"`
	State          string          `json:"state"`
	Template       string          `json:"template,omitempty"`
	Runtime        string          `json:"runtime,omitempty"`
	Isolation      string          `json:"isolation,omitempty"`
	Lifetime       string          `json:"lifetime,omitempty"`
	Project        string          `json:"project,omitempty"`
	Usage          *lsUsage        `json:"usage,omitempty"`
	DiskBytes      *int64          `json:"disk_bytes,omitempty"`
	DiskFreeBytes  *int64          `json:"disk_free_bytes,omitempty"`
	DiskTotalBytes *int64          `json:"disk_total_bytes,omitempty"`
	Slots          *protocol.Slots `json:"slots,omitempty"`
	Mesh           any             `json:"mesh,omitempty"`
	Duplicate      bool            `json:"duplicate,omitempty"`
	Devices        []string        `json:"devices,omitempty"`
	Tailnet        *Tailnet        `json:"tailnet,omitempty"`
	// Facts is what the peer reported in its last pull; only a node that pulls from this chief has them.
	Facts             *protocol.NodeFacts `json:"facts,omitempty"`
	OpVersion         string              `json:"op_version,omitempty"`
	OpVersionReason   string              `json:"op_version_reason,omitempty"`
	NotFollowingChief string              `json:"not_following_chief,omitempty"`
	// WaitingForChief is the chief's start time while a follower has not pulled since and the limit has not run out.
	WaitingForChief string `json:"waiting_for_chief,omitempty"`
}

// Tailnet is a node host's state on the tailnet; "unknown" when this machine has not joined or no peer matches.
type Tailnet struct {
	Name     string     `json:"name"`
	State    string     `json:"state"`
	LastSeen *time.Time `json:"last_seen"`
}

type lsPeerMesh struct {
	Device   string     `json:"device"`
	State    string     `json:"state"`
	LastSeen *time.Time `json:"last_seen"`
	Roles    []string   `json:"roles,omitempty"`
	Tags     []string   `json:"tags,omitempty"`
}

type lsSelfMesh struct {
	Name   string `json:"name"`
	Device string `json:"device"`
	Login  string `json:"login"`
}

type lsRuntime struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Error     string `json:"error,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

type Doc struct {
	Hosts     []Host      `json:"hosts"`
	Runtime   *lsRuntime  `json:"runtime,omitempty"`
	Runtimes  []lsRuntime `json:"runtimes"`
	MeshError string      `json:"mesh_error,omitempty"`
}

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "ls",
		Summary: "list every host with its state and resource use",
		Usage:   "op node ls [--json]",
		Handler: func(c base.Call) (base.Result, error) {
			doc, err := listHosts(deps, c.Trace)
			if err != nil {
				return base.Result{}, err
			}
			return base.Result{Text: lsText(doc), Data: doc}, nil
		},
	}
}

func listHosts(deps base.Deps, trace string) (Doc, error) {
	if deps.StateDir == "" {
		return Doc{}, base.Failed("run: op node ls", "cannot find the state folder: no home folder")
	}
	ctx, cancel := context.WithTimeout(context.Background(), link.LsTimeout)
	defer cancel()
	file, err := hosts.Load(deps.StateDir)
	if err != nil {
		return Doc{}, base.Failed("fix "+hosts.Path(deps.StateDir)+", then run the command again", "%v", err)
	}

	wMode, wErr := workers.Read(deps.StateDir)
	iso, _ := workers.Record(deps.StateDir)
	var def container.Runtime
	if wErr == nil && iso != nil && wMode.Contained() && iso.Offers[string(wMode)] != "" {
		def, _ = deps.Runtimes(iso.Offers[string(wMode)])
	}
	runsContainers := def != nil

	doc := Doc{Runtimes: []lsRuntime{}}
	// The default runtime first (when this node runs contained workers), then each runtime a host uses, once each.
	var order []container.Runtime
	namesBy := map[string][]string{}
	byName := map[string]container.Runtime{}
	if runsContainers {
		order = append(order, def)
		byName[def.Name()] = def
	}
	for _, h := range file.Hosts {
		if h.Kind != hosts.KindContainer {
			continue
		}
		if container.Retired(h.Container.RuntimeName()) {
			continue // a legacy row is listed as unknown: its engine is gone
		}
		rt, err := hostenv.HostRuntime(deps, h)
		if err != nil {
			return Doc{}, err
		}
		if _, seen := byName[rt.Name()]; !seen {
			byName[rt.Name()] = rt
			order = append(order, rt)
		}
		namesBy[rt.Name()] = append(namesBy[rt.Name()], h.Name)
	}

	type answer struct {
		status lsRuntime
		found  map[string]container.Container
		usage  map[string]container.Usage
	}
	answers := map[string]answer{}
	for _, rt := range order {
		a := answer{status: lsRuntime{Name: rt.Name(), Available: true}}
		if err := rt.Check(ctx); err != nil {
			if !errors.Is(err, container.ErrUnavailable) {
				return Doc{}, base.Failed("run: op node ls", "%v", err)
			}
			a.status.Available = false
			a.status.Error = err.Error()
			a.status.Hint = hostenv.UnavailableHint(rt, err)
		} else if names := namesBy[rt.Name()]; len(names) > 0 {
			if a.found, a.usage, err = query(ctx, rt, names); err != nil {
				return Doc{}, base.Failed("run: op node ls", "%v", err)
			}
		}
		answers[rt.Name()] = a
		doc.Runtimes = append(doc.Runtimes, a.status)
	}
	if runsContainers {
		rt := answers[def.Name()].status
		doc.Runtime = &rt
	}

	var slots *protocol.Slots
	if s, ok, err := projecthost.Slots(ctx, deps.StateDir, deps.Runtimes); err == nil && ok {
		slots = &s
	}
	for _, h := range file.Hosts {
		if h.Kind == hosts.KindLocal {
			doc.Hosts = append(doc.Hosts, Host{Name: h.Name, Kind: h.Kind, NodeKind: localNodeKind(deps, runsContainers, wMode, def), State: "up", OpVersion: buildinfo.Version, Slots: slots})
			continue
		}
		if h.Kind == hosts.KindNode {
			doc.Hosts = append(doc.Hosts, NodeRow(h))
			continue
		}
		row := Host{Name: h.Name, Kind: h.Kind, State: "unknown", Template: h.Container.Template, Lifetime: h.Container.Lifetime, Project: h.Container.Project, Runtime: h.Container.RuntimeName()}
		if rt, ok := byName[row.Runtime]; ok {
			row.Isolation = hostenv.IsolationName(rt)
		}
		if row.Project == "" {
			row.NodeKind = isolationKind(row.Isolation == "vm") + "-node"
		} else if row.NodeKind = file.RuntimeKind(h); row.NodeKind == "" {
			row.NodeKind = workerKind(row.Isolation == "vm")
		}
		if a := answers[row.Runtime]; a.status.Available {
			c, ok := a.found[h.Name]
			switch {
			case !ok:
				row.State = "missing"
			default:
				row.State = c.State
				if u, ok := a.usage[h.Name]; ok && c.State == "running" {
					row.Usage = &lsUsage{CPUs: c.CPUs, MemoryLimitBytes: u.MemoryLimitBytes, MemoryUsedBytes: u.MemoryUsedBytes, CPUUsedSeconds: u.CPUUsedSeconds}
				}
			}
		}
		doc.Hosts = append(doc.Hosts, row)
	}
	if err := AddPeers(ctx, deps, trace, file.Hosts, &doc); err != nil {
		return Doc{}, err
	}
	var peers sync.WaitGroup
	for i := range doc.Hosts {
		row := &doc.Hosts[i]
		if row.Kind != hosts.KindNode || row.State != "online" || row.Duplicate {
			continue
		}
		peers.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			name := row.Name
			if row.Tailnet != nil && row.Tailnet.Name != "" {
				name = row.Tailnet.Name
			}
			conn, err := link.ConnectPeer(ctx, deps, name, trace)
			if err != nil || conn == nil {
				return
			}
			defer conn.Close()
			var st node.StatsResult
			if conn.Call(ctx, "node.stats", node.StatsParams{}, &st) == nil {
				row.Slots = st.Slots
			}
		})
	}
	peers.Wait()
	diskRT := def
	if diskRT == nil && iso != nil && iso.Offers[string(workers.Container)] != "" {
		diskRT, _ = deps.Runtimes(iso.Offers[string(workers.Container)])
	}
	addDisk(ctx, deps, diskRT, &doc)
	return doc, nil
}

func isolationKind(vm bool) string {
	if vm {
		return "vm"
	}
	return "ctr"
}

// workerKind is a worker's kind when its node names none: vm, else container.
func workerKind(vm bool) string {
	if vm {
		return "vm"
	}
	return "container"
}

func localNodeKind(deps base.Deps, runsContainers bool, mode workers.Mode, rt container.Runtime) string {
	switch {
	case os.Getenv("OP_CONTAINER") == "1":
		return "ctr-node"
	case runsContainers && mode == workers.VM:
		return "vm-host"
	case runsContainers:
		return isolationKind(hostenv.IsolationName(rt) == "vm") + "-host"
	default:
		return "host"
	}
}

// NodeRow is a node host's row before the tailnet is asked: state unknown.
func NodeRow(h hosts.Host) Host {
	return Host{Name: h.Name, Kind: h.Kind, NodeKind: "node", State: "unknown", Tailnet: &Tailnet{Name: h.TailnetName(), State: "unknown"}}
}

// AddPeers asks the local node for the tailnet's peers, but only on a machine that has joined:
// a machine that has not joined starts no node for op node ls.
func AddPeers(ctx context.Context, deps base.Deps, trace string, configured []hosts.Host, doc *Doc) error {
	cfg, joined, err := mesh.LoadConfig(deps.StateDir)
	if err != nil {
		return base.Failed("fix "+filepath.Join(deps.StateDir, "mesh.json")+", then run the command again", "%v", err)
	}
	if !joined {
		return nil
	}
	localIdx := slices.IndexFunc(doc.Hosts, func(h Host) bool { return h.Kind == hosts.KindLocal })
	if localIdx >= 0 {
		doc.Hosts[localIdx].OpVersion = ""
	}
	conn, err := link.ConnectLocal(ctx, deps, trace)
	if err != nil {
		if localIdx >= 0 {
			doc.Hosts[localIdx].OpVersionReason = "local node hello unavailable"
		}
		doc.MeshError = err.Error()
		fmt.Fprintf(os.Stderr, "op: no node rows: %s\n", doc.MeshError)
		return nil
	}
	defer conn.Close()
	chiefRole := slices.Contains(conn.Hello.Roles, protocol.NodeRoleChief)
	if localIdx >= 0 {
		if chiefRole {
			doc.Hosts[localIdx].NodeKind = "chief"
		}
		doc.Hosts[localIdx].OpVersion = conn.Hello.OpVersion
		if conn.Hello.OpVersion == "" {
			doc.Hosts[localIdx].OpVersionReason = "local node hello omitted op_version"
		}
	}
	if conn.Hello.Caller.Role == protocol.RoleWorker {
		return nil
	}
	var res mesh.PeersResult
	if err := conn.Call(ctx, "mesh.peers", struct{}{}, &res); err != nil {
		var perr *protocol.Error
		switch {
		case errors.As(err, &perr) && perr.Code == protocol.CodeForbidden:
		case errors.As(err, &perr) && perr.Code == protocol.CodeFailed:
			doc.MeshError = perr.Message
			fmt.Fprintf(os.Stderr, "tailnet not up: %s\nhint: %s\n", perr.Message, perr.Hint)
		default:
			doc.MeshError = err.Error()
			fmt.Fprintf(os.Stderr, "op: no node rows: %s\n", doc.MeshError)
		}
		return nil
	}
	facts, haveFacts := peerFacts(ctx, conn)
	isChief := haveFacts && chiefRole
	var started time.Time
	if isChief {
		started = chiefStart(ctx, conn)
	}
	within := followWithin()
	if localIdx >= 0 {
		doc.Hosts[localIdx].Mesh = lsSelfMesh{Name: cfg.Name, Device: res.Self.Device, Login: res.Self.Login}
	}
	containers, kinds := map[string]string{}, map[string]string{}
	for _, p := range res.Peers {
		maps.Copy(kinds, p.ContainerKinds)
		var engine string
		if f := facts[nodeOf(p)]; f != nil {
			engine = f.Engine
		}
		for _, c := range p.Containers {
			containers[c] = engine
		}
	}
	for _, p := range mesh.VisiblePeers(res.Peers, func(n string) bool { return hosts.KnowsPeer(configured, n) }, time.Now()) {
		parentEngine, remoteContainer := containers[p.Name]
		kind := peerNodeKind(deps, p, facts[nodeOf(p)], parentEngine, kinds[p.Name], remoteContainer)
		m := lsPeerMesh{Device: p.Device, State: p.State, LastSeen: p.LastSeen, Roles: p.Roles, Tags: p.Tags}
		if i := slices.IndexFunc(doc.Hosts, func(h Host) bool { return nodeHostMatchesPeer(h, p) }); i >= 0 {
			h := &doc.Hosts[i]
			h.Mesh = m
			h.Tailnet.State, h.Tailnet.LastSeen = p.State, p.LastSeen
			h.State = p.State
			h.NodeKind = kind
			applyPeer(h, p, facts, isChief, remoteContainer, started, within)
			continue
		}
		if p.Duplicate {
			if i := slices.IndexFunc(doc.Hosts, func(h Host) bool { return h.Name == p.Name && h.Duplicate }); i >= 0 {
				doc.Hosts[i].Devices = append(doc.Hosts[i].Devices, p.Device)
				continue
			}
		}
		if i := slices.IndexFunc(doc.Hosts, func(h Host) bool { return h.Name == p.Name && h.Kind != hosts.KindLocal && h.Mesh == nil }); i >= 0 {
			doc.Hosts[i].Mesh = m
			if doc.Hosts[i].Kind == hosts.KindNode {
				doc.Hosts[i].NodeKind = kind
			}
			markConflict(&doc.Hosts[i], p)
			applyPeer(&doc.Hosts[i], p, facts, isChief, remoteContainer, started, within)
			continue
		}
		row := Host{Name: p.Name, Kind: "node", NodeKind: kind, State: p.State, Mesh: m}
		applyPeer(&row, p, facts, isChief, remoteContainer, started, within)
		markConflict(&row, p)
		doc.Hosts = append(doc.Hosts, row)
	}
	return nil
}

func peerNodeKind(deps base.Deps, p mesh.PeerInfo, facts *protocol.NodeFacts, parentEngine, parentKind string, remoteContainer bool) string {
	var engine, suffix string
	switch {
	case slices.Contains(p.Roles, protocol.NodeRoleChief):
		return "chief"
	case p.State != "online":
		return "node"
	case slices.Contains(p.Tags, "tag:op-worker") && parentKind != "":
		return parentKind
	case slices.Contains(p.Tags, "tag:op-worker"):
		engine = parentEngine
	case remoteContainer:
		engine, suffix = parentEngine, "-node"
	case facts == nil:
		return "node"
	case facts.Engine == "":
		return "host"
	default:
		engine, suffix = facts.Engine, "-host"
	}
	if engine != "" {
		if rt, err := hostenv.ResolveRuntime(deps, engine); err == nil {
			if suffix == "" {
				return workerKind(hostenv.IsolationName(rt) == "vm")
			}
			return isolationKind(hostenv.IsolationName(rt) == "vm") + suffix
		}
	}
	return "node"
}

// markConflict turns a row into the one conflict row for a name that two online devices answer to.
func markConflict(h *Host, p mesh.PeerInfo) {
	if !p.Duplicate {
		return
	}
	h.Duplicate, h.State, h.Devices = true, "conflict", []string{p.Device}
}

// nodeHostMatchesPeer folds a peer into a node row that has not met one: the names agree.
func nodeHostMatchesPeer(row Host, p mesh.PeerInfo) bool {
	if row.Kind != hosts.KindNode || row.Tailnet == nil || row.Tailnet.State != "unknown" || row.Tailnet.Name != p.Name {
		return false
	}
	return true
}

func query(ctx context.Context, rt container.Runtime, names []string) (map[string]container.Container, map[string]container.Usage, error) {
	list, err := rt.List(ctx, names)
	if err != nil {
		return nil, nil, err
	}
	found := map[string]container.Container{}
	var running []string
	for _, c := range list {
		found[c.Name] = c
		if c.State == "running" {
			running = append(running, c.Name)
		}
	}
	stats, err := rt.Usage(ctx, running)
	if err != nil {
		return nil, nil, err
	}
	usage := map[string]container.Usage{}
	for _, u := range stats {
		usage[u.Name] = u
	}
	return found, usage, nil
}

func lsText(doc Doc) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	for _, h := range doc.Hosts {
		ver := ""
		if h.OpVersion != "" {
			ver = "\t" + h.OpVersion
		} else if h.OpVersionReason != "" {
			ver = "\tunknown (" + h.OpVersionReason + ")"
		}
		line := h.Name + "\t" + h.NodeKind + "\t" + h.State + ver + isolationText(h) + lastSeenText(h) + nodeNotes(h)
		if u := h.Usage; u != nil {
			cpus := ""
			if u.CPUs > 0 {
				cpus = fmt.Sprintf("%d cpus", u.CPUs)
			}
			line += fmt.Sprintf("\t%s\t%s / %s", cpus, formatBytes(u.MemoryUsedBytes), formatBytes(u.MemoryLimitBytes))
		}
		if h.Kind == hosts.KindLocal || h.Kind == hosts.KindNode {
			line += "\tslots "
			if h.Slots == nil {
				line += "-"
			} else {
				line += fmt.Sprintf("%d/%d", h.Slots.Used, h.Slots.Limit)
			}
		}
		if h.DiskBytes != nil {
			line += "\tdisk " + formatBytes(*h.DiskBytes)
		}
		if s := freeDiskText(h.DiskFreeBytes, h.DiskTotalBytes); s != "" {
			line += "\tfree " + s
		}
		fmt.Fprintln(w, line)
		if h.Facts != nil {
			fmt.Fprintln(w, factsText(h.Facts))
		}
	}
	w.Flush()
	for _, r := range doc.Runtimes {
		if !r.Available {
			fmt.Fprintf(&b, "runtime %s unavailable: %s; %s\n", r.Name, r.Error, r.Hint)
		}
	}
	return b.String()
}

func nodeNotes(h Host) string {
	notes := ""
	if h.Duplicate {
		notes += " conflict: " + strings.Join(h.Devices, ", ")
	}
	if h.NotFollowingChief != "" {
		notes += "  not following chief (" + h.NotFollowingChief + ")"
	}
	if h.WaitingForChief != "" {
		if at, err := time.Parse(time.RFC3339, h.WaitingForChief); err == nil {
			notes += "  waiting for chief pull since chief start " + sessions.Age(time.Since(at)) + " ago"
		}
	}
	return notes
}

func isolationText(h Host) string {
	if h.Isolation == "" {
		return ""
	}
	return " isolation " + h.Isolation
}

func lastSeenText(h Host) string {
	if h.State != "offline" {
		return ""
	}
	var seen *time.Time
	if h.Tailnet != nil {
		seen = h.Tailnet.LastSeen
	} else if m, ok := h.Mesh.(lsPeerMesh); ok && h.Kind == "node" {
		seen = m.LastSeen
	}
	if seen == nil {
		return ""
	}
	return " (last seen " + sessions.Age(time.Since(*seen)) + " ago)"
}

func formatBytes(n int64) string {
	const mib = 1 << 20
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%d MiB", n/mib)
}

func nodeOf(p mesh.PeerInfo) string { return strings.TrimPrefix(p.Device, mesh.DevicePrefix) }

func applyPeer(h *Host, p mesh.PeerInfo, facts map[string]*protocol.NodeFacts, isChief, remoteContainer bool, started time.Time, within time.Duration) {
	h.Facts = facts[nodeOf(p)]
	if p.State != "online" {
		return
	}
	h.OpVersion = p.OpVersion
	if h.OpVersion == "" {
		h.OpVersionReason = "peer hello omitted op_version"
	}
	if !isChief || remoteContainer || h.Kind == hosts.KindContainer || slices.Contains(p.Tags, "tag:op-worker") || slices.Contains(p.Tags, "tag:op-chief") || slices.Contains(p.Roles, "chief") {
		return
	}
	if h.Facts != nil {
		if at, err := time.Parse(time.RFC3339, h.Facts.ReportedAt); err == nil && time.Since(at) > within {
			h.NotFollowingChief = "last config pull " + sessions.Age(time.Since(at)) + " ago"
		}
		return
	}
	switch {
	case started.IsZero():
		h.NotFollowingChief = "no config pull"
	case time.Since(started) <= within:
		h.WaitingForChief = started.UTC().Format(time.RFC3339)
	default:
		h.NotFollowingChief = "no config pull in " + sessions.Age(within) + " since chief start"
	}
}

// FollowWithin is how long a follower may go without a config pull before ls calls it not following.
const FollowWithin = 2 * fleet.PollEvery

func followWithin() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("OP_FOLLOW_WITHIN")); err == nil && d >= time.Nanosecond {
		return d
	}
	return FollowWithin
}

// chiefStart is when the chief node started; zero if node.stats fails.
func chiefStart(ctx context.Context, conn *client.Conn) time.Time {
	var st struct {
		StartedAt time.Time `json:"started_at"`
	}
	if conn.Call(ctx, "node.stats", struct{}{}, &st) != nil {
		return time.Time{}
	}
	return st.StartedAt
}

// peerFacts asks the local node what its pulling peers reported. A caller the role table refuses does not ask.
func peerFacts(ctx context.Context, conn *client.Conn) (map[string]*protocol.NodeFacts, bool) {
	if !authz.Allows(conn.Hello.Caller, "config.facts") {
		return nil, false
	}
	var res struct {
		Nodes []struct {
			Node string `json:"node"`
			protocol.NodeFacts
		} `json:"nodes"`
	}
	if conn.Call(ctx, "config.facts", struct{}{}, &res) != nil {
		return nil, false
	}
	out := make(map[string]*protocol.NodeFacts, len(res.Nodes))
	for _, n := range res.Nodes {
		f := n.NodeFacts
		f.Tools = slices.Clone(f.Tools)
		for i := range f.Tools {
			f.Tools[i].Path = ""
		}
		out[n.Node] = &f
	}
	return out, true
}

// factsText is the line under a node row: its tools and engine.
func factsText(f *protocol.NodeFacts) string {
	tools := make([]string, 0, len(f.Tools))
	for _, t := range f.Tools {
		tools = append(tools, strings.TrimSpace(t.Name+" "+t.Version))
	}
	line := "  tools: " + strings.Join(tools, "; ")
	if len(tools) == 0 {
		line = "  tools: none"
	}
	if f.Engine != "" && f.Engine != "none" {
		line += "; engine: " + f.Engine
	}
	if f.DiskBytes != nil {
		line += "; disk: " + formatBytes(*f.DiskBytes)
	}
	if s := freeDiskText(f.DiskFreeBytes, f.DiskTotalBytes); s != "" {
		line += "; free: " + s
	}
	return line
}

func freeDiskText(free, total *int64) string {
	if free == nil || total == nil {
		return ""
	}
	s := formatBytes(*free) + "/" + formatBytes(*total)
	if *total > 0 && *free*10 < *total {
		s += " LOW DISK"
	}
	return s
}

// addDisk sets what this node's op objects hold in the default runtime and the state mount's free/total bytes
// on the local row; a measurement that fails leaves its fields absent.
func addDisk(ctx context.Context, deps base.Deps, rt container.Runtime, doc *Doc) {
	i := slices.IndexFunc(doc.Hosts, func(h Host) bool { return h.Kind == hosts.KindLocal })
	if i < 0 {
		return
	}
	if id, err := authz.NodeID(deps.StateDir); err == nil {
		if n, ok, err := sweep.Disk(ctx, rt, id); err == nil && ok {
			doc.Hosts[i].DiskBytes = &n
		}
	}
	if free, total, ok := sweep.DiskFree(deps.StateDir); ok {
		doc.Hosts[i].DiskFreeBytes = &free
		doc.Hosts[i].DiskTotalBytes = &total
	}
}
