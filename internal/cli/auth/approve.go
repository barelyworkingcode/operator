package auth

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/owner"
)

func approveSub(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "approve",
		Summary: "list the asks a chief waits on, answer one, or manage a standing release grant; only the owner says yes",
		Usage:   "op owner approve [<id> [--no] | --release-grant [--repo <dir>] [--no-browser] | --release-grant --no] [--json]",
		Args:    []base.Arg{{Name: "id", Summary: "the ask to answer, as op owner approve lists it"}},
		Flags: []base.Flag{
			{Name: "--no", Summary: "answer no (or with --release-grant: revoke the active standing release grant)"},
			{Name: "--release-grant", Summary: "sign a 12-hour standing grant for op release add (up to 6 clean origin/main releases), or revoke it with --no"},
			{Name: "--repo", Value: "dir", Summary: "with --release-grant: git repo whose refs/remotes/origin/main is checked (default: project \"operator\")"},
			{Name: "--no-browser", Summary: "with --release-grant: open nothing; print the code and URL"},
		},
		Handler: func(c base.Call) (base.Result, error) {
			_, grant := c.Flags["--release-grant"]
			_, no := c.Flags["--no"]
			repo, hasRepo := c.Flags["--repo"]
			_, noBrowser := c.Flags["--no-browser"]
			if grant && len(c.Args) > 0 {
				return base.Result{}, base.Usage("run: op help owner approve", "--release-grant takes no ask id")
			}
			if !grant && (hasRepo || noBrowser) {
				return base.Result{}, base.Usage("run: op help owner approve", "--repo and --no-browser require --release-grant")
			}
			if grant && no && (hasRepo || noBrowser) {
				return base.Result{}, base.Usage("run: op help owner approve", "--release-grant --no revokes the active grant and takes no --repo or --no-browser")
			}
			conn, err := link.ConnectLocal(context.Background(), deps, c.Trace)
			if err != nil {
				return base.Result{}, err
			}
			defer conn.Close()
			if grant && no {
				var res struct {
					ID      string `json:"id"`
					Answer  string `json:"answer"`
					Revoked bool   `json:"revoked"`
				}
				if err := conn.Call(context.Background(), "approve", map[string]string{"kind": owner.AskRevoke}, &res); err != nil {
					return base.Result{}, link.NodeCallError(hosts.Local, err)
				}
				text := "no active release grant\n"
				if res.Revoked {
					text = "release grant revoked\n"
				}
				return base.Result{Text: text, Data: res}, nil
			}
			if grant {
				params := map[string]string{"kind": "release_grant"}
				if repo != "" {
					params["repo"] = repo
				}
				var asked struct {
					owner.FlowInfo
					ReleaseGrant *owner.ReleaseGrantStatus `json:"release_grant,omitempty"`
				}
				if err := link.AskedCall(conn, "login.begin", params, &asked); err != nil {
					return base.Result{}, err
				}
				if g := asked.ReleaseGrant; g != nil {
					return base.Result{
						Text: fmt.Sprintf("release grant signed: %s, %d releases, expires %s\n", g.ID, g.MaxReleases, g.ExpiresAt),
						Data: asked,
					}, nil
				}
				info := asked.FlowInfo
				if !c.JSON {
					if _, err := io.WriteString(deps.Stdout, fmt.Sprintf("code: %s\nurl: %s\n", info.Code, info.URL)); err != nil {
						return base.Result{}, base.Failed("check where stdout goes", "write to stdout: %v", err)
					}
				}
				if !noBrowser && (link.IsTerminal(deps.Stdin) || link.StderrIsTerminal()) {
					openEnrolPage(info.URL)
				}
				var st owner.FlowStatus
				if err := conn.Stream(context.Background(), "login.wait", map[string]string{"flow": info.Flow}, func(json.RawMessage) error { return nil }, &st); err != nil {
					return base.Result{}, link.NodeCallError(hosts.Local, err)
				}
				data := struct {
					owner.FlowInfo
					State        string                    `json:"state"`
					ReleaseGrant *owner.ReleaseGrantStatus `json:"release_grant,omitempty"`
				}{info, st.State, st.ReleaseGrant}
				switch st.State {
				case owner.FlowLoggedIn:
					if st.ReleaseGrant != nil {
						data.ExpiresAt = st.ReleaseGrant.ExpiresAt
						return base.Result{
							Text: fmt.Sprintf("release grant signed: %s, %d releases, expires %s\n", st.ReleaseGrant.ID, st.ReleaseGrant.MaxReleases, st.ReleaseGrant.ExpiresAt),
							Data: data,
						}, nil
					}
					return base.Result{Text: "release grant signed\n", Data: data}, nil
				case owner.FlowExpired:
					return base.Result{}, &base.Error{Message: "the code expired before the passkey was used", Hint: "run: op owner approve --release-grant", Code: base.CodeTimedOut}
				default:
					return base.Result{}, base.Failed("run: op owner approve --release-grant", "the release grant did not finish: %s", st.Error)
				}
			}
			if len(c.Args) == 0 {
				var out struct {
					Asks         []owner.Ask               `json:"asks"`
					ReleaseGrant *owner.ReleaseGrantStatus `json:"release_grant,omitempty"`
				}
				if err := conn.Call(context.Background(), "asks", struct{}{}, &out); err != nil {
					return base.Result{}, link.NodeCallError(hosts.Local, err)
				}
				text := asksText(out.Asks)
				if g := out.ReleaseGrant; g != nil && g.Active {
					text += fmt.Sprintf("release grant %s: %d/%d used, expires %s\n", g.ID, g.Used, g.MaxReleases, g.ExpiresAt)
				}
				return base.Result{Text: text, Data: out}, nil
			}
			kind := owner.AskYes
			if no {
				kind = owner.AskNo
			}
			if err := conn.Call(context.Background(), "approve", map[string]string{"id": c.Args[0], "kind": kind}, nil); err != nil {
				return base.Result{}, link.NodeCallError(hosts.Local, err)
			}
			return base.Result{Text: fmt.Sprintf("answered %s: %s\n", c.Args[0], kind), Data: map[string]string{"id": c.Args[0], "answer": kind}}, nil
		},
	}
}

func asksText(asks []owner.Ask) string {
	if len(asks) == 0 {
		return "no pending asks\n"
	}
	var b strings.Builder
	for _, a := range asks {
		topic := ""
		if a.Topic != "" {
			topic = "  [topic " + a.Topic + "]"
		}
		fmt.Fprintf(&b, "%s  session %s%s  %s\n    effect: %s\n    expires: %s\n", a.ID, a.Session, topic, a.Command, a.Effect, a.ExpiresAt)
	}
	b.WriteString("answer: op owner approve <id>   (or --no)\n")
	return b.String()
}
