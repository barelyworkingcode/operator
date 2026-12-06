package pair

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"fmt"
	"strings"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/session"
)

// Verb is the pair noun: add and rm call the node methods pair and unpair, ls calls pairs.
func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "pair",
		Summary: "pair two sessions; matters only for worker-to-worker sends (a chief already reaches any session)",
		Usage:   "op pair add|rm|ls",
		Subs: []base.Verb{
			pairSub(deps, "add", "pair", "pair two sessions"),
			pairSub(deps, "rm", "unpair", "end the pair of two sessions"),
			pairsSub(deps),
		},
	}
}

func pairSub(deps base.Deps, sub, method, summary string) base.Verb {
	return base.Verb{
		Name:    sub,
		Summary: summary,
		Usage:   "op pair " + sub + " <a> <b> [--json]",
		Args: []base.Arg{
			{Name: "a", Summary: "a session: name, local/name or <peer>/name", Required: true},
			{Name: "b", Summary: "a session; both on one peer node, or one here and one on a peer: each node keeps its own record, so a worker there may message the one here", Required: true},
		},
		Handler: func(c base.Call) (base.Result, error) {
			ta, err := link.ParseSessionTarget(c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			tb, err := link.ParseSessionTarget(c.Args[1])
			if err != nil {
				return base.Result{}, err
			}
			ta.Host, tb.Host = link.NodeHost(deps, ta.Host), link.NodeHost(deps, tb.Host)
			if ta.Host != hosts.Local && tb.Host != hosts.Local && ta.Host != tb.Host {
				return base.Result{}, base.Usage("a pair is between two sessions on one node, or one here and one on a peer", "%q and %q are on two different other nodes", c.Args[0], c.Args[1])
			}
			// Both on one peer: that peer stores the pair as two local names.
			onPeer := ""
			if ta.Host != hosts.Local && ta.Host == tb.Host {
				onPeer = ta.Host
			} else if ta.Host != hosts.Local {
				ta, tb = tb, ta
			}
			params := session.PairParams{A: ta.Name, B: tb.Name}
			if onPeer == "" && tb.Host != hosts.Local {
				params.Host = tb.Host
			}
			if params.Host != "" {
				// The peer checks its own record, so it is written first, naming this node's session: a peer that
				// refuses or is offline leaves nothing here. Over the tailnet it reads the other node from the caller.
				var peerRes session.PairResult
				if err := link.CallNode(deps, params.Host, c.Trace, method, session.PairParams{A: params.B, B: params.A, Host: params.Host}, &peerRes); err != nil {
					return base.Result{}, err
				}
			}
			var res session.PairResult
			if onPeer != "" {
				if err := link.CallNode(deps, onPeer, c.Trace, method, params, &res); err != nil {
					return base.Result{}, err
				}
			} else if err := link.CallLocal(deps, c, method, params, &res); err != nil {
				return base.Result{}, err
			}
			a, b := params.A, params.B
			if onPeer != "" {
				a, b = onPeer+"/"+a, onPeer+"/"+b
			} else if params.Host != "" {
				b = params.Host + "/" + b
			}
			text := fmt.Sprintf("%s and %s are paired\n", a, b)
			switch {
			case method == "pair" && !res.Changed:
				text = fmt.Sprintf("%s and %s were already paired\n", a, b)
			case method == "unpair" && res.Changed:
				text = fmt.Sprintf("%s and %s are no longer paired\n", a, b)
			case method == "unpair":
				text = fmt.Sprintf("%s and %s were not paired\n", a, b)
			}
			return base.Result{Text: text, Data: res}, nil
		},
	}
}

func pairsSub(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "ls",
		Summary: "list the pairs of sessions that may send to each other",
		Usage:   "op pair ls [--json]",
		Handler: func(c base.Call) (base.Result, error) {
			var res session.PairsResult
			if err := link.CallLocal(deps, c, "pairs", struct{}{}, &res); err != nil {
				return base.Result{}, err
			}
			return base.Result{Text: pairsText(res.Pairs), Data: res}, nil
		},
	}
}

func pairsText(ps []authz.Pair) string {
	if len(ps) == 0 {
		return "no pairs\n"
	}
	var b strings.Builder
	for _, p := range ps {
		fmt.Fprintf(&b, "%s  %s <-> %s  since %s\n", p.ID, p.A.Name, p.B.Name, p.EstablishedAt)
	}
	return b.String()
}
