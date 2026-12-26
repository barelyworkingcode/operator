package port

import (
	"context"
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
	"barelyworkingcode/operator/internal/protocol"
)

const (
	shareDefineUsage  = "op port share define <sourceNode>:<targetPort> <localPort> --name <label> [--containers] [--json]"
	shareLsUsage      = "op port share ls [--json]"
	shareEnableUsage  = "op port share enable <name> [--json]"
	shareDisableUsage = "op port share disable <name> [--json]"
	shareRmUsage      = "op port share rm <name> [--json]"
)

var shareNamePattern = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

// shareVerb is the port share noun: define, ls, enable, disable and rm manage the persistent shared-service rules.
func shareVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "share",
		Summary: "define a persistent rule that opens a loopback service on one node on a local port on every other node",
		Usage:   "op port share define|ls|enable|disable|rm",
		Subs: []base.Verb{
			{
				Name:    "define",
				Summary: "listen on localhost:<localPort> on every online node but the source, forwarding to <sourceNode>:<targetPort>",
				Usage:   shareDefineUsage,
				Args: []base.Arg{
					{Name: "source", Summary: "<node>:<port> of the service to share; <node> is a mesh node name or local", Required: true},
					{Name: "localPort", Summary: "the port every other node listens on", Required: true},
				},
				Flags: []base.Flag{
					{Name: "--name", Value: "label", Summary: "the rule name, up to 40 characters of a-z, 0-9 and -"},
					{Name: "--containers", Summary: "listen inside every worker container too, whatever its project"},
				},
				Handler: func(c base.Call) (base.Result, error) { return shareDefine(deps, c) },
			},
			{
				Name:    "ls",
				Summary: "list the shared-service rules of the mesh",
				Usage:   shareLsUsage,
				Handler: func(c base.Call) (base.Result, error) { return shareLs(deps, c) },
			},
			{
				Name:    "enable",
				Summary: "open the listeners of a shared-service rule again",
				Usage:   shareEnableUsage,
				Args:    []base.Arg{{Name: "name", Summary: "the rule name", Required: true}},
				Handler: func(c base.Call) (base.Result, error) { return shareSetEnabled(deps, c, true) },
			},
			{
				Name:    "disable",
				Summary: "close the listeners of a shared-service rule, keeping the rule",
				Usage:   shareDisableUsage,
				Args:    []base.Arg{{Name: "name", Summary: "the rule name", Required: true}},
				Handler: func(c base.Call) (base.Result, error) { return shareSetEnabled(deps, c, false) },
			},
			{
				Name:    "rm",
				Summary: "remove a shared-service rule from every online node",
				Usage:   shareRmUsage,
				Args:    []base.Arg{{Name: "name", Summary: "the rule name", Required: true}},
				Handler: func(c base.Call) (base.Result, error) { return shareRm(deps, c) },
			},
		},
	}
}

// shareNodes lists the local node first, then each online mesh peer as a mesh name; worker container nodes only
// when containers is set.
func shareNodes(ctx context.Context, deps base.Deps, c base.Call, containers bool) ([]string, error) {
	peers, err := link.AskPeers(ctx, deps, c.Trace)
	if err != nil {
		return nil, err
	}
	nodes := []string{}
	seen := map[string]bool{}
	add := func(n string) {
		if n != "" && !seen[n] {
			seen[n] = true
			nodes = append(nodes, n)
		}
	}
	add(peers.Self.Name)
	for _, p := range peers.Peers {
		if p.State == "online" && strings.HasPrefix(p.Device, mesh.DevicePrefix) && (containers || !slices.Contains(p.Tags, protocol.TagWorker)) {
			add(p.Name)
		}
	}
	if len(nodes) == 0 {
		return nil, base.Failed("run: op node join", "%s has no mesh name, so there is no node to share to", hosts.Local)
	}
	return nodes, nil
}

func hasCode(err error, code int) bool {
	var be *base.Error
	return errors.As(err, &be) && be.Code == code
}

// peerGone returns nil when err means a peer gave no reply, else the error that fails the command.
func peerGone(deps base.Deps, c base.Call, local string, err error) error {
	var be *base.Error
	if !errors.As(err, &be) || !be.Silent {
		return err
	}
	// The local node carries the call, so its own stop looks the same from here: ask it.
	return call(context.Background(), deps, c, local, "share.ls", struct{}{}, nil)
}

func shareDefine(deps base.Deps, c base.Call) (base.Result, error) {
	if len(c.Args) != 2 {
		return base.Result{}, usageErr(shareDefineUsage, "pass a source <node>:<port> and a local port")
	}
	src, err := parseEnd(deps, c.Args[0], shareDefineUsage)
	if err != nil {
		return base.Result{}, err
	}
	localPort, err := strconv.Atoi(c.Args[1])
	if err != nil || localPort < 1 || localPort > 65535 {
		return base.Result{}, usageErr(shareDefineUsage, "%q is not a port from 1 to 65535", c.Args[1])
	}
	name := c.Flags["--name"]
	if !shareNamePattern.MatchString(name) {
		return base.Result{}, usageErr(shareDefineUsage, "--name is required: 1 to 40 characters of a-z, 0-9 and -")
	}
	_, containers := c.Flags["--containers"]
	id, err := newID()
	if err != nil {
		return base.Result{}, err
	}
	rule := portmap.ShareRule{ID: id, Name: name, Source: src, LocalPort: localPort, Containers: containers, Enabled: true}
	nodes, err := shareNodes(context.Background(), deps, c, containers)
	if err != nil {
		return base.Result{}, err
	}
	// Local first, then the source: those two failures fail the command. A peer whose local port is
	// taken is reported and skipped; in a real mesh each node has its own loopback.
	ordered := []string{nodes[0]}
	if !slices.Contains(ordered, src.Node) {
		ordered = append(ordered, src.Node)
	}
	ordered = append(ordered, nodes...)
	seen := map[string]bool{}
	ordered = slices.DeleteFunc(ordered, func(n string) bool {
		if seen[n] {
			return true
		}
		seen[n] = true
		return false
	})
	var first portmap.ShareRule
	var done []string
	var missed, unreachable []string
	for _, node := range ordered {
		var res portmap.ShareRule
		if err := call(context.Background(), deps, c, node, "share.add", rule, &res); err != nil {
			// A listed peer that is gone, gives no reply or has the local port taken is named and skipped. The
			// local node, the source and any other refusal fail the command.
			if node != nodes[0] && node != src.Node {
				if hasCode(err, base.CodeExists) {
					missed = append(missed, node)
					continue
				}
				if err = peerGone(deps, c, nodes[0], err); err == nil {
					unreachable = append(unreachable, node)
					continue
				}
			}
			for _, n := range done {
				_ = call(context.Background(), deps, c, n, "share.rm", map[string]string{"name": name}, nil)
			}
			return base.Result{}, err
		}
		if len(done) == 0 {
			first = res
		}
		done = append(done, node)
	}
	text := fmt.Sprintf("shared %s: %s as localhost:%d\n", name, c.Args[0], localPort)
	for _, node := range missed {
		text += fmt.Sprintf("not listening on %s: 127.0.0.1:%d is in use\n", node, localPort)
	}
	for _, node := range unreachable {
		text += fmt.Sprintf("not reached: %s\n", node)
	}
	return base.Result{Text: text, Data: first}, nil
}

func shareLs(deps base.Deps, c base.Call) (base.Result, error) {
	ctx := context.Background()
	nodes, err := shareNodes(ctx, deps, c, true)
	if err != nil {
		return base.Result{}, err
	}
	// The first node that reports a rule wins: the local node's copy is the one the owner sees.
	byName := map[string]portmap.ShareRule{}
	for _, node := range nodes {
		var res struct {
			Shares []portmap.ShareRule `json:"shares"`
		}
		if err := call(ctx, deps, c, node, "share.ls", struct{}{}, &res); err != nil {
			if node == nodes[0] {
				return base.Result{}, err
			}
			continue
		}
		for _, r := range res.Shares {
			if _, ok := byName[r.Name]; !ok {
				byName[r.Name] = r
			}
		}
	}
	rules := make([]portmap.ShareRule, 0, len(byName))
	for _, r := range byName {
		rules = append(rules, r)
	}
	slices.SortStableFunc(rules, func(a, b portmap.ShareRule) int { return a.Created.Compare(b.Created) })
	return base.Result{Text: sharesText(rules), Data: map[string]any{"shares": rules}}, nil
}

func sharesText(rules []portmap.ShareRule) string {
	if len(rules) == 0 {
		return "no shares\n"
	}
	var b strings.Builder
	for _, r := range rules {
		state := "disabled"
		if r.Enabled {
			state = "enabled"
		}
		fmt.Fprintf(&b, "%s  %s:%d as localhost:%d  %s  age %s\n", r.Name, r.Source.Node, r.Source.Port, r.LocalPort, state, time.Since(r.Created).Round(time.Second))
	}
	return b.String()
}

func shareSetEnabled(deps base.Deps, c base.Call, enabled bool) (base.Result, error) {
	if len(c.Args) != 1 {
		usage := shareDisableUsage
		if enabled {
			usage = shareEnableUsage
		}
		return base.Result{}, usageErr(usage, "pass a rule name")
	}
	method := "share.disable"
	verb := "disabled"
	if enabled {
		method, verb = "share.enable", "enabled"
	}
	nodes, err := shareNodes(context.Background(), deps, c, true)
	if err != nil {
		return base.Result{}, err
	}
	var first portmap.ShareRule
	var hostNodes []string
	var hostNodesErr error
	hostNodesFetched := false
	defineSet := func() ([]string, error) {
		if !hostNodesFetched {
			hostNodesFetched = true
			hostNodes, hostNodesErr = shareNodes(context.Background(), deps, c, false)
		}
		return hostNodes, hostNodesErr
	}
	text := fmt.Sprintf("%s share %s\n", verb, c.Args[0])
	for _, node := range nodes {
		var res portmap.ShareRule
		if err := call(context.Background(), deps, c, node, method, map[string]string{"name": c.Args[0]}, &res); err != nil {
			if node != nodes[0] {
				if err = peerGone(deps, c, nodes[0], err); err == nil {
					text += fmt.Sprintf("not reached: %s\n", node)
					continue
				}
				// A live peer that missed define has no rule to enable. Add the local node's copy,
				// but only to a peer define would have included for this rule: a --containers rule,
				// a host peer from the define set without --containers, or the source node.
				if enabled && hasCode(err, base.CodeNotFound) {
					eligible := first.Containers || node == first.Source.Node
					if !eligible {
						set, herr := defineSet()
						if herr != nil {
							return base.Result{}, herr
						}
						eligible = slices.Contains(set, node)
					}
					if eligible {
						var res portmap.ShareRule
						if aerr := call(context.Background(), deps, c, node, "share.add", first, &res); aerr != nil {
							if aerr = peerGone(deps, c, nodes[0], aerr); aerr == nil {
								text += fmt.Sprintf("not reached: %s\n", node)
							} else if hasCode(aerr, base.CodeExists) {
								text += fmt.Sprintf("not listening on %s: 127.0.0.1:%d is in use\n", node, first.LocalPort)
							} else {
								return base.Result{}, aerr
							}
						}
					}
					continue
				}
				if hasCode(err, base.CodeNotFound) || hasCode(err, base.CodeExists) {
					continue
				}
			}
			return base.Result{}, err
		}
		if node == nodes[0] {
			first = res
		}
	}
	return base.Result{Text: text, Data: first}, nil
}

func shareRm(deps base.Deps, c base.Call) (base.Result, error) {
	if len(c.Args) != 1 {
		return base.Result{}, usageErr(shareRmUsage, "pass a rule name")
	}
	nodes, err := shareNodes(context.Background(), deps, c, true)
	if err != nil {
		return base.Result{}, err
	}
	text := "removed share " + c.Args[0] + "\n"
	for _, node := range nodes {
		if err := call(context.Background(), deps, c, node, "share.rm", map[string]string{"name": c.Args[0]}, nil); err != nil {
			if node != nodes[0] {
				if err = peerGone(deps, c, nodes[0], err); err == nil {
					text += fmt.Sprintf("not reached: %s\n", node)
					continue
				}
				if hasCode(err, base.CodeNotFound) {
					continue
				}
			}
			return base.Result{}, err
		}
	}
	return base.Result{Text: text, Data: map[string]any{"name": c.Args[0], "removed": true}}, nil
}
