package gitcred

import (
	"barelyworkingcode/operator/internal/cli/base"

	"errors"
	"fmt"

	"barelyworkingcode/operator/internal/gitcred"
	"barelyworkingcode/operator/internal/secret"
)

type gitCredentialDoc struct {
	Action   string `json:"action"`
	Answered bool   `json:"answered"`
}

// Verb is not wrapped in refusingWorker: a worker's own git calls it.
func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "git-credential",
		Hidden:  true,
		Summary: "answer git's credential request from an environment variable; stores nothing",
		Usage:   "op git-credential [--env <VAR>] [--host <host[:port]>]... <get|store|erase> [--json]",
		Args:    []base.Arg{{Name: "action", Summary: "get, store or erase", Required: true}},
		Flags: []base.Flag{
			{Name: "--env", Value: "VAR", Summary: "the variable that holds the token; default GH_TOKEN"},
			{Name: "--host", Value: "host[:port]", Summary: "a host to answer for; default github.com; repeatable", Repeat: true},
		},
		Handler: func(c base.Call) (base.Result, error) {
			action := c.Args[0]
			if action != "get" && action != "store" && action != "erase" {
				return base.Result{}, base.Usage("run: op help git-credential", "unknown action %q: use get, store or erase", action)
			}
			name := "GH_TOKEN"
			if v, ok := c.Flags["--env"]; ok {
				name = v
			}
			if err := secret.ValidEnvName(name); err != nil {
				return base.Result{}, base.Usage("run: op help git-credential", "--env: %v", err)
			}
			doc := gitCredentialDoc{Action: action}
			if action != "get" {
				return base.Result{Data: doc}, nil
			}
			hosts := c.Lists["--host"]
			if len(hosts) == 0 {
				hosts = []string{"github.com"}
			}
			out, answered, err := gitcred.Answer(deps.Stdin, deps.LookupEnv, hosts, name)
			if err != nil && !errors.Is(err, gitcred.ErrUnset) {
				return base.Result{}, base.Failed("pipe git's request on stdin", "%v", err)
			}
			if err != nil {
				return base.Result{}, base.Failed(fmt.Sprintf("bind one: op container set <host> --secret <name>=env:%s, then start a new session", name),
					"%s is not set in this session", name)
			}
			doc.Answered = answered
			return base.Result{Text: out, Data: doc}, nil
		},
	}
}
