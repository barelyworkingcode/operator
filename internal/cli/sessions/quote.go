package sessions

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"fmt"
	"strings"

	"barelyworkingcode/operator/internal/session"
)

// Quoter gates worker text into op-data blocks: on only when stdout is not a terminal and --json is off.
type Quoter struct {
	deps  base.Deps
	trace string
	on    bool
}

func NewQuoter(deps base.Deps, c base.Call) *Quoter {
	return &Quoter{deps: deps, trace: c.Trace, on: !c.JSON && !link.IsTerminal(deps.Stdout)}
}

func (q *Quoter) Active() bool { return q.on }

// Block is "" when the quoter is off or body is empty.
func (q *Quoter) Block(t link.SessionTarget, what, body string) string {
	if !q.on || body == "" {
		return ""
	}
	return QuoteData(t.String(), what, body)
}

// QuestionBlocks is the question block, then the recommendation block when it is non-empty.
func (q *Quoter) QuestionBlocks(t link.SessionTarget, qu session.Question) string {
	return q.Block(t, "question", qu.Question) + q.Block(t, "recommendation", qu.Recommendation)
}

// QuoteData wraps body in a block whose tag suffix the body does not contain. An empty body gives no block.
func QuoteData(source, what, body string) string {
	if body == "" {
		return ""
	}
	tag := "op-data-" + session.DrawSuffix(body)
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	return fmt.Sprintf("<%s source=%q what=%q>\n%s</%s>\n", tag, source, what, body, tag)
}
