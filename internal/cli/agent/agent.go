// Package agent is op agent ls|show: the named agents a node carries and the instructions a launch would
// select. Both verbs only read.
package agent

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"barelyworkingcode/operator/internal/agent"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/hosts"
)

type fileInfo struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
}

type shown struct {
	Name         string     `json:"name"`
	Description  string     `json:"description"`
	Source       string     `json:"source"`
	Revision     string     `json:"revision"`
	Files        []fileInfo `json:"files"`
	Instructions string     `json:"instructions"`
}

func Verb(deps base.Deps) base.Verb {
	subs := []base.Verb{
		{
			Name:    "ls",
			Summary: "list the named agents",
			Usage:   "op agent ls [--json]",
			Handler: ls(deps),
		},
		{
			Name:    "show",
			Summary: "print an agent's instructions, files and revision, as a launch would select them",
			Usage:   "op agent show <name> [--json]",
			Args:    []base.Arg{{Name: "name", Summary: "the agent's name", Required: true}},
			Handler: show(deps),
		},
	}
	return base.Verb{
		Name:    "agent",
		Summary: "list and read the named agents a session can start with",
		Usage:   "op agent <ls|show> ...",
		Subs:    subs,
	}
}

func ls(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		var res agent.LsResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "agent.ls", struct{}{}, &res); err != nil {
			return base.Result{}, err
		}
		if res.Agents == nil {
			res.Agents = []agent.Entry{}
		}
		var b strings.Builder
		w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tSOURCE\tREVISION\tDESCRIPTION")
		for _, e := range res.Agents {
			desc := e.Description
			if e.Invalid != "" {
				desc = "invalid: " + e.Invalid
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Name, e.Source, short(e.Revision), desc)
		}
		w.Flush()
		return base.Result{Text: b.String(), Data: res}, nil
	}
}

func show(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		var res agent.ShowResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "agent.show", agent.ShowParams{Name: c.Args[0]}, &res); err != nil {
			return base.Result{}, err
		}
		s := res.Snapshot
		doc := shown{Name: s.Name, Description: res.Description, Source: s.Source, Revision: s.Revision, Files: []fileInfo{}, Instructions: s.Instructions()}
		var b strings.Builder
		b.WriteString(doc.Instructions)
		if !strings.HasSuffix(doc.Instructions, "\n") {
			b.WriteByte('\n')
		}
		b.WriteString("\nfiles:\n")
		for _, f := range s.Files {
			doc.Files = append(doc.Files, fileInfo{Path: f.Path, Bytes: len(f.Data)})
			fmt.Fprintf(&b, "  %s  %d bytes\n", f.Path, len(f.Data))
		}
		fmt.Fprintf(&b, "revision: %s (%s)\n", s.Revision, s.Source)
		return base.Result{Text: b.String(), Data: doc}, nil
	}
}

func short(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}
