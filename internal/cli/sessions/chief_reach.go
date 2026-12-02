package sessions

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"context"
	"errors"
	"strings"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/session"
)

const ReachArg = "the session name, local/name or <host>/name; a name this node does not hold is looked up on the mesh; chief is the chief of staff session, here or on one node of the mesh"

// AnsweredTarget names the session that answered: the alias chief answers with the session that holds it.
func AnsweredTarget(t link.SessionTarget, answered string) link.SessionTarget {
	t.Name = answered
	return t
}

// ParseReachTarget is link.ParseSessionTarget. bare is true for the literal chief only, and search for any
// other name with no slash: local/name and <host>/name are exact addresses with no search.
func ParseReachTarget(arg string) (t link.SessionTarget, bare, search bool, err error) {
	t, err = link.ParseSessionTarget(arg)
	if err != nil || strings.Contains(arg, "/") {
		return t, false, false, err
	}
	bare = arg == session.ChiefAlias
	return t, bare, !bare, nil
}

// Reach is ReachChief for the chief alias and ReachSession for a name to search the mesh for.
func Reach(deps base.Deps, t link.SessionTarget, bare, search bool, trace string, attempt func(link.SessionTarget) error) (link.SessionTarget, error) {
	if search {
		return ReachSession(deps, t, trace, attempt)
	}
	return ReachChief(deps, t, bare, trace, attempt)
}

// pickChief is the one chief a bare address may go to, from the names of the nodes that hold one.
func pickChief(names []string) (host string, err error) {
	switch len(names) {
	case 0:
		return "", &base.Error{
			Message: "no chief session is running on this node or on any node of the mesh",
			Hint:    "run: op start chief, on the node that should host the chief; a node on an older op does not show up",
			Code:    base.CodeNotFound,
		}
	case 1:
		return names[0], nil
	}
	return "", &base.Error{
		Message: "chiefs run on several nodes: " + strings.Join(names, ", "),
		Hint:    `name one: op send <node>/chief "…"`,
		Code:    base.CodeExists,
	}
}

func isNoChief(err error) bool {
	var e *base.Error
	return errors.As(err, &e) && e.Code == base.CodeNotFound && e.Message == session.NoChiefMessage
}

// ReachChief runs attempt on t. A bare chief that this node does not hold goes on to the one
// node that does, and the target it reached comes back. The first attempt fails before any
// side effect on the node, so a second attempt cannot repeat one.
func ReachChief(deps base.Deps, t link.SessionTarget, bare bool, trace string, attempt func(link.SessionTarget) error) (link.SessionTarget, error) {
	err := attempt(t)
	if bare {
		if node := topicElsewhereNode(err); node != "" {
			return reachTopicPM(t, node, err, attempt)
		}
	}
	if !bare || !isNoChief(err) {
		return t, err
	}
	if deps.StateDir == "" {
		return t, err
	}
	if _, joined, lerr := mesh.LoadConfig(deps.StateDir); lerr != nil || !joined {
		return t, err
	}
	found, cerr := meshCall[mesh.ChiefsResult](deps, trace, "mesh.chiefs", struct{}{})
	if cerr != nil {
		return t, base.Failed("run: op node ls", "%s, and the mesh did not answer: %s", session.NoChiefMessage, cerr.Error())
	}
	if len(found.Nodes) == 0 && found.Offline != "" {
		remote := link.SessionTarget{Host: found.Offline, Name: session.ChiefAlias}
		return remote, attempt(remote)
	}
	host, perr := pickChief(found.Nodes)
	if perr != nil {
		return t, perr
	}
	remote := link.SessionTarget{Host: host, Name: session.ChiefAlias}
	return remote, attempt(remote)
}

func topicElsewhereNode(err error) string {
	var e *base.Error
	if errors.As(err, &e) {
		return e.Node
	}
	return ""
}

// reachTopicPM sends to the node that holds the bound worker's topic. It never falls back to the
// root chief or the mesh search: a topic's report goes to its PM or fails.
func reachTopicPM(t link.SessionTarget, node string, first error, attempt func(link.SessionTarget) error) (link.SessionTarget, error) {
	remote := link.SessionTarget{Host: node, Name: session.ChiefAlias}
	err := attempt(remote)
	if err == nil {
		return remote, nil
	}
	var re *base.Error
	if errors.As(err, &re) && (re.Code == base.CodeNotRunning || re.Code == base.CodeUsage || re.Code == base.CodeForbidden) {
		return t, err
	}
	var e *base.Error
	if errors.As(first, &e) {
		return t, base.Failed(e.Hint+" when the node is back", "%s and did not answer", e.Message)
	}
	return t, err
}

func meshCall[R any](deps base.Deps, trace, method string, params any) (R, error) {
	var res R
	ctx := context.Background()
	conn, err := link.ConnectLocal(ctx, deps, trace)
	if err != nil {
		return res, err
	}
	defer conn.Close()
	if err := conn.Call(ctx, method, params, &res); err != nil {
		var zero R
		return zero, link.NodeCallError(hosts.Local, err)
	}
	return res, nil
}
