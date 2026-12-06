package sessions

import (
	"errors"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/mesh"
)

func isNoSession(err error) bool {
	var e *base.Error
	return errors.As(err, &e) && e.Code == base.CodeNotFound && strings.HasPrefix(e.Message, "no session \"")
}

// ReachSession runs attempt on t. A bare name this node does not hold goes on to the one node of
// the mesh that does, and the target it reached comes back. The first attempt fails before any
// side effect on the node, so a second attempt cannot repeat one.
func ReachSession(deps base.Deps, t link.SessionTarget, trace string, attempt func(link.SessionTarget) error) (link.SessionTarget, error) {
	err := attempt(t)
	if !isNoSession(err) || deps.StateDir == "" {
		return t, err
	}
	if _, joined, lerr := mesh.LoadConfig(deps.StateDir); lerr != nil || !joined {
		return t, err
	}
	var found mesh.FindResult
	if ferr := link.CallLocal(deps, base.Call{Trace: trace}, "mesh.find", mesh.FindParams{Name: t.Name}, &found); ferr != nil {
		return t, base.Failed("run: op node ls", "%s, and the mesh did not answer: %s", err.Error(), ferr.Error())
	}
	switch len(found.Nodes) {
	case 0:
		return t, err
	case 1:
		remote := link.SessionTarget{Host: found.Nodes[0], Name: t.Name}
		return remote, attempt(remote)
	}
	forms := make([]string, len(found.Nodes))
	for i, n := range found.Nodes {
		forms[i] = link.SessionTarget{Host: n, Name: t.Name}.String()
	}
	return t, &base.Error{
		Message: "sessions named " + t.Name + " are on several nodes: " + strings.Join(forms, ", "),
		Hint:    "name one: " + forms[0],
		Code:    base.CodeExists,
	}
}
