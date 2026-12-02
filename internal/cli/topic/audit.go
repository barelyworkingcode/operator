package topic

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/topic"
)

const auditPage = 100

// audit is op topic audit <id> [--after <n>] [--json]. It reads every page of the topic's lifecycle audit.
func audit(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		id := c.Args[0]
		if err := checkID(id); err != nil {
			return base.Result{}, err
		}
		return readPages(deps, c, id, "audit", "row", auditPage,
			func(after int) ([]topic.AuditRow, int, error) {
				var res session.TopicAuditResult
				err := link.CallLocal(deps, c, "topic.audit", session.TopicAuditParams{ID: id, After: after, Limit: auditPage}, &res)
				return res.Lines, res.Last, err
			},
			func(r topic.AuditRow) int { return r.N }, auditText)
	}
}

// auditText is one row as a person reads it: N TIME ACTOR ACTION TARGET OUTCOME COMMAND.
func auditText(r topic.AuditRow) string {
	actor := oneLine(r.Actor.Role) + "@" + oneLine(r.Actor.Node)
	if r.Actor.Session != "" {
		actor += "/" + oneLine(r.Actor.Session)
	}
	command := "-"
	if len(r.Argv) > 0 {
		quoted := make([]string, len(r.Argv))
		for i, a := range r.Argv {
			quoted[i] = shellQuote(oneLine(a))
		}
		command = strings.Join(quoted, " ")
	}
	return fmt.Sprintf("%d %s %s %s %s %s %s\n", r.N, r.Time.UTC().Format(time.RFC3339), actor, oneLine(r.Action), oneLine(r.Target), oneLine(r.Outcome), command)
}

var plainArg = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// shellQuote quotes an argument for display only.
func shellQuote(s string) string {
	if plainArg.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
