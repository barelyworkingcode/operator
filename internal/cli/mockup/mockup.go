// Package mockup holds the verbs that show the chief's mockups on the page.
package mockup

import (
	"fmt"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/page"
)

// Verb is op page mockup, a sub-verb of op page.
func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "mockup",
		Summary: "open the mockup in mockups/<slug>/ of the chief's folder as a pane on every open page",
		Usage:   "op page mockup <slug> [--json]",
		Args:    []base.Arg{{Name: "slug", Summary: "the folder name under mockups/ in the chief's folder", Required: true}},
		Handler: open(deps),
	}
}

func open(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if len(c.Args) != 1 {
			return base.Result{}, base.Usage("run: op page mockup <slug>", "pass one mockup slug")
		}
		var res page.MockupOpenResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "mockup.open", page.MockupOpenParams{Slug: c.Args[0]}, &res); err != nil {
			return base.Result{}, err
		}
		text := fmt.Sprintf("opened mockup %s (%s) on the page\n", res.Slug, sessions.OneLine(res.Title))
		if res.Viewers == 0 {
			text = fmt.Sprintf("registered mockup %s; no page is open yet: run op page link --open\n", res.Slug)
		}
		return base.Result{Text: text, Data: res}, nil
	}
}
