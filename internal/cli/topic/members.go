package topic

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/session"
)

// members is op topic members: the sessions of this node bound to the caller's own topic.
func members(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		var res session.MembersResult
		if err := link.CallLocal(deps, c, "topic.members", struct{}{}, &res); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: membersText(res.Members), Data: res}, nil
	}
}

func membersText(ms []session.Member) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	for _, m := range ms {
		fmt.Fprintf(w, "%s\t%s\t%s\n", m.Target, oneLine(m.Agent), m.State)
	}
	w.Flush()
	return b.String()
}
