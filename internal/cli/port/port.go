// Package port is op port: map a loopback TCP port on one mesh node to a loopback port on another.
package port

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/portmap"
)

const (
	addUsage = "op port add <srcNode>:<srcPort> <dstNode>:<dstPort> [--ttl <duration>] [--name <label>] [--json]"
	lsUsage  = "op port ls [<node>] [--json]"
	rmUsage  = "op port rm <id>|<srcNode>:<srcPort> [--json]"
)

// Verb is the port noun: add, ls and rm manage the mesh port maps.
func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "port",
		Summary: "operator and root chief only: map a loopback TCP port on one mesh node to a loopback port on another",
		Usage:   "op port add|ls|rm",
		Subs: []base.Verb{
			{
				Name:    "add",
				Summary: "listen on 127.0.0.1:<srcPort> of <srcNode> and forward to 127.0.0.1:<dstPort> of <dstNode>",
				Usage:   addUsage,
				Args: []base.Arg{
					{Name: "src", Summary: "<node>:<port> that listens; <node> is a mesh node name or local", Required: true},
					{Name: "dst", Summary: "<node>:<port> that the connections reach", Required: true},
				},
				Flags: []base.Flag{
					{Name: "--ttl", Value: "duration", Summary: "remove the map after this long, such as 30m or 2h"},
					{Name: "--name", Value: "label", Summary: "a label of up to 40 characters of a-z, 0-9 and -"},
				},
				Handler: func(c base.Call) (base.Result, error) { return add(deps, c) },
			},
			{
				Name:    "ls",
				Summary: "list the port maps of the mesh, or those with <node> at either end",
				Usage:   lsUsage,
				Args:    []base.Arg{{Name: "node", Summary: "a mesh node name or local"}},
				Handler: func(c base.Call) (base.Result, error) { return ls(deps, c) },
			},
			shareVerb(deps),
			{
				Name:    "rm",
				Summary: "close a port map and its open connections",
				Usage:   rmUsage,
				Args:    []base.Arg{{Name: "map", Summary: "the map id, or <srcNode>:<srcPort>", Required: true}},
				Handler: func(c base.Call) (base.Result, error) { return rm(deps, c) },
			},
		},
	}
}

var namePattern = regexp.MustCompile(`^[a-z0-9-]{0,40}$`)

func usageErr(usage, format string, a ...any) *base.Error {
	return base.Usage("usage: "+usage, format, a...)
}

// parseEnd reads <node>:<port>, resolving local to this node's mesh name.
func parseEnd(deps base.Deps, arg, usage string) (portmap.End, error) {
	i := strings.LastIndex(arg, ":")
	if i <= 0 {
		return portmap.End{}, usageErr(usage, "%q is not <node>:<port>", arg)
	}
	port, err := strconv.Atoi(arg[i+1:])
	if err != nil || port < 1 || port > 65535 {
		return portmap.End{}, usageErr(usage, "%q is not a port from 1 to 65535", arg[i+1:])
	}
	node, err := resolveNode(deps, arg[:i])
	return portmap.End{Node: node, Port: port}, err
}

// resolveNode turns local into this node's mesh name, which is the name every other node knows it by.
func resolveNode(deps base.Deps, node string) (string, error) {
	if node != hosts.Local {
		return node, nil
	}
	cfg, joined, err := mesh.LoadConfig(deps.StateDir)
	if err != nil || !joined {
		return "", base.Failed("run: op node join", "this node has not joined the mesh, so local has no mesh name")
	}
	return cfg.Name, nil
}

// call runs one method on a node.
func call(ctx context.Context, deps base.Deps, c base.Call, node, method string, params, out any) error {
	conn, err := link.ConnectHost(ctx, deps, node, c.Trace)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.Call(ctx, method, params, out); err != nil {
		return link.NodeCallError(node, err)
	}
	return nil
}

// parseTTL reads --ttl as whole seconds, rounding up; "" means no ttl.
func parseTTL(v string) (int64, error) {
	if v == "" {
		return 0, nil
	}
	d, err := base.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, usageErr(addUsage, "%q is not a duration above zero, such as 30m or 2h", v)
	}
	return int64((d + time.Second - 1) / time.Second), nil
}

func newID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", base.Failed("", "make a map id: %v", err)
	}
	return hex.EncodeToString(b[:]), nil
}

func add(deps base.Deps, c base.Call) (base.Result, error) {
	if len(c.Args) != 2 {
		return base.Result{}, usageErr(addUsage, "pass a source and a target")
	}
	src, err := parseEnd(deps, c.Args[0], addUsage)
	if err != nil {
		return base.Result{}, err
	}
	dst, err := parseEnd(deps, c.Args[1], addUsage)
	if err != nil {
		return base.Result{}, err
	}
	if src.Node == dst.Node {
		return base.Result{}, usageErr(addUsage, "the source and the target are both on %s", src.Node)
	}
	name := c.Flags["--name"]
	if !namePattern.MatchString(name) {
		return base.Result{}, usageErr(addUsage, "%q is not a label of up to 40 characters of a-z, 0-9 and -", name)
	}
	ttl, err := parseTTL(c.Flags["--ttl"])
	if err != nil {
		return base.Result{}, err
	}
	id, err := newID()
	if err != nil {
		return base.Result{}, err
	}
	ctx := context.Background()
	m := portmap.Map{ID: id, Src: src, Dst: dst, Name: name}
	var res portmap.Map
	if err := call(ctx, deps, c, dst.Node, "port.add", portmap.AddParams{Map: m, Side: "dst", TTLSeconds: ttl}, &res); err != nil {
		return base.Result{}, err
	}
	if err := call(ctx, deps, c, src.Node, "port.add", portmap.AddParams{Map: m, Side: "src", TTLSeconds: ttl}, &res); err != nil {
		_ = call(ctx, deps, c, dst.Node, "port.rm", map[string]string{"id": id}, nil)
		return base.Result{}, err
	}
	return base.Result{Text: fmt.Sprintf("port %s: %s -> %s\n", id, c.Args[0], c.Args[1]), Data: res}, nil
}

// sweep lists every map held as a source, on this node and on each node of the mesh.
func sweep(ctx context.Context, deps base.Deps, c base.Call) ([]portmap.Map, error) {
	var local struct {
		Maps []portmap.Map `json:"maps"`
	}
	if err := call(ctx, deps, c, hosts.Local, "port.ls", struct{}{}, &local); err != nil {
		return nil, err
	}
	maps := local.Maps
	// Peers come from the tailnet, as for op cp, so a node that has no row in hosts.json is asked too.
	// A peer that is offline, or that refuses or does not know port.ls, adds no maps.
	peers, err := link.AskPeers(ctx, deps, c.Trace)
	if err != nil {
		return nil, err
	}
	asked := map[string]bool{peers.Self.Name: true}
	for _, p := range peers.Peers {
		if p.State != "online" || !strings.HasPrefix(p.Device, mesh.DevicePrefix) || asked[p.Name] {
			continue
		}
		asked[p.Name] = true
		conn, err := link.ConnectPeer(ctx, deps, p.Name, c.Trace)
		if conn == nil || err != nil {
			continue
		}
		var res struct {
			Maps []portmap.Map `json:"maps"`
		}
		err = conn.Call(ctx, "port.ls", struct{}{}, &res)
		_ = conn.Close()
		if err != nil {
			continue
		}
		for _, m := range res.Maps {
			if !slices.ContainsFunc(maps, func(o portmap.Map) bool { return o.ID == m.ID }) {
				maps = append(maps, m)
			}
		}
	}
	slices.SortStableFunc(maps, func(a, b portmap.Map) int { return a.Created.Compare(b.Created) })
	return maps, nil
}

func ls(deps base.Deps, c base.Call) (base.Result, error) {
	if len(c.Args) > 1 {
		return base.Result{}, usageErr(lsUsage, "pass at most one node")
	}
	filter := ""
	if len(c.Args) == 1 {
		n, err := resolveNode(deps, c.Args[0])
		if err != nil {
			return base.Result{}, err
		}
		filter = n
	}
	maps, err := sweep(context.Background(), deps, c)
	if err != nil {
		return base.Result{}, err
	}
	shown := []portmap.Map{}
	for _, m := range maps {
		if filter == "" || m.Src.Node == filter || m.Dst.Node == filter {
			shown = append(shown, m)
		}
	}
	return base.Result{Text: mapsText(shown), Data: map[string]any{"maps": shown}}, nil
}

func mapsText(maps []portmap.Map) string {
	if len(maps) == 0 {
		return "no port maps\n"
	}
	var b strings.Builder
	for _, m := range maps {
		name := m.Name
		if name == "" {
			name = "-"
		}
		ttl := "-"
		if !m.Expires.IsZero() {
			ttl = time.Until(m.Expires).Round(time.Second).String()
		}
		fmt.Fprintf(&b, "%s  %s:%d -> %s:%d  %s  conns %d  bytes %d  age %s  ttl %s\n", m.ID, m.Src.Node, m.Src.Port, m.Dst.Node, m.Dst.Port,
			name, m.Conns, m.Bytes, time.Since(m.Created).Round(time.Second), ttl)
	}
	return b.String()
}

func rm(deps base.Deps, c base.Call) (base.Result, error) {
	if len(c.Args) != 1 {
		return base.Result{}, usageErr(rmUsage, "pass a map id or <srcNode>:<srcPort>")
	}
	arg := c.Args[0]
	var byEnd *portmap.End
	if strings.Contains(arg, ":") {
		e, err := parseEnd(deps, arg, rmUsage)
		if err != nil {
			return base.Result{}, err
		}
		byEnd = &e
	}
	ctx := context.Background()
	maps, err := sweep(ctx, deps, c)
	if err != nil {
		return base.Result{}, err
	}
	i := slices.IndexFunc(maps, func(m portmap.Map) bool {
		if byEnd != nil {
			return m.Src == *byEnd
		}
		return m.ID == arg
	})
	if i < 0 {
		return base.Result{}, &base.Error{Message: "no port map " + arg, Hint: "run: op port ls", Code: base.CodeNotFound}
	}
	m := maps[i]
	for _, node := range []string{m.Src.Node, m.Dst.Node} {
		err := call(ctx, deps, c, node, "port.rm", map[string]string{"id": m.ID}, nil)
		var be *base.Error
		if err != nil && !(errors.As(err, &be) && be.Code == base.CodeNotFound) {
			return base.Result{}, err
		}
	}
	return base.Result{Text: "removed port " + m.ID + "\n", Data: map[string]any{"id": m.ID, "removed": true}}, nil
}
