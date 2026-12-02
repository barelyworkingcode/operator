package resume

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/host"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"
	"barelyworkingcode/operator/internal/cli/vault"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/peerworkers"
	"barelyworkingcode/operator/internal/project"

	"context"
	"errors"
	"fmt"
	"strings"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
)

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "resume",
		Summary: "start an exited or dead session again on its conversation",
		Usage:   "op resume <session> [--json]",
		Args:    []base.Arg{{Name: "session", Summary: sessions.SessionArg, Required: true}},
		Handler: func(c base.Call) (base.Result, error) {
			t, err := link.ParseSessionTarget(c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			res, err := ResumeSession(deps, t, c.Trace)
			if err != nil {
				return base.Result{}, err
			}
			target := t.String()
			doc := struct {
				session.ResumeResult
				Target string `json:"target"`
			}{res, target}
			return base.Result{Text: resumeText(target, res), Data: doc}, nil
		},
	}
}

// ResumeSession sends resume for t with its worker project's or host's bound secrets.
func ResumeSession(deps base.Deps, t link.SessionTarget, trace string) (session.ResumeResult, error) {
	ctx := context.Background()
	place, placeProject, err := peerworkers.Place(deps.StateDir, t.Host)
	if err != nil {
		return session.ResumeResult{}, base.Failed("check hosts.json and the worker records", "%v", err)
	}
	if placeProject != "" {
		if err := checkProjectHost(deps, place, placeProject, ""); err != nil {
			return session.ResumeResult{}, err
		}
	}
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return session.ResumeResult{}, err
	}
	row, known := file.Find(t.Host)
	worker := row.Container != nil && row.Container.Worker
	var secrets []session.Secret
	switch {
	case worker:
		var ls session.ProjectLsResult
		if err := link.CallNode(deps, hosts.Local, trace, "project.ls", session.ProjectLsParams{}, &ls); err != nil {
			return session.ResumeResult{}, err
		}
		secrets, err = vault.WorkerSecrets(deps, ls.Projects, row.Container.Project)
	case known:
		secrets, err = vault.BoundSecrets(deps, t.Host)
	}
	if err != nil {
		return session.ResumeResult{}, err
	}
	holds, err := vault.HostHoldsSecrets(deps, t.Host)
	if err != nil {
		return session.ResumeResult{}, err
	}
	conn, err := link.ConnectHostVia(link.WithStart(ctx), deps, t.Host, trace, !holds && !worker)
	if err != nil {
		return session.ResumeResult{}, err
	}
	defer conn.Close()
	params := session.ResumeParams{Name: t.Name, Secrets: secrets}
	var rows session.PsResult
	if err := conn.Call(ctx, "ps", session.PsParams{}, &rows); err != nil {
		return session.ResumeResult{}, link.NodeCallError(t.Host, err)
	}
	for _, row := range rows.Sessions {
		if placeProject == "" && row.Name == t.Name && row.Role == session.SessionRoleWorker && !row.Terminal {
			if err := checkProjectHost(deps, place, row.Project, row.Dir); err != nil {
				return session.ResumeResult{}, err
			}
		}
		if row.Name == t.Name && row.Config != "" {
			if conn.Hello.Caller.Remote() {
				_, values, err := sessions.ConfigValues(ctx, conn, deps.Secrets, t.Host, row.Tool, row.Config)
				if err != nil {
					return session.ResumeResult{}, err
				}
				params.ConfigValues = values
				break
			}
			file, err := hostenv.HostLoad(deps)
			if err != nil {
				return session.ResumeResult{}, err
			}
			if _, ok := file.Find(t.Host); !ok {
				return session.ResumeResult{}, hostenv.HostNotFound(t.Host)
			}
			found := false
			if tool, ok := file.ToolFor(t.Host, row.Tool); ok {
				if row.Project != "" {
					if pf, perr := project.Load(deps.StateDir); perr == nil {
						if proj, ok := pf.Find(row.Project); ok {
							tool = proj.ToolWith(tool)
						}
					}
				}
				if config, err := tool.Config(row.Config); err == nil {
					found = true
					configSecrets, err := session.ResolveConfigSecrets(deps.Secrets, row.Tool, config, t.Host)
					if err != nil {
						return session.ResumeResult{}, link.NodeCallError(t.Host, err)
					}
					params.ConfigSecrets = &configSecrets
				}
			}
			if !found {
				return session.ResumeResult{}, &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("tool %s has no configuration %s on %s", row.Tool, row.Config, t.Host), Hint: "op tool ls " + t.Host}
			}
		}
	}
	var res session.ResumeResult
	if err := conn.Call(ctx, "resume", params, &res); err != nil {
		return session.ResumeResult{}, link.NodeCallError(t.Host, err)
	}
	return res, nil
}

func checkProjectHost(deps base.Deps, place, name, dir string) error {
	projects, err := project.Load(deps.StateDir)
	if err != nil {
		return base.Failed("check projects.json", "%v", err)
	}
	if r := projects.CheckHost(place, name, dir); r != nil {
		return base.Usage(r.Hint(), "%s", r.Error())
	}
	return nil
}

func resumeText(target string, res session.ResumeResult) string {
	out := fmt.Sprintf("%s resumed (%s)\n", target, res.State)
	if n := len(res.HeldIDs); n > 0 {
		out += fmt.Sprintf("%d held message(s) delivered: %s\n", n, strings.Join(res.HeldIDs, ", "))
	}
	return out + UnansweredText(target, res)
}

// UnansweredText is the line naming the messages that had no reply when the session ended, or "".
func UnansweredText(target string, res session.ResumeResult) string {
	n := len(res.UnansweredIDs)
	if n == 0 {
		return ""
	}
	noun, pronoun := "message had", "it"
	if n > 1 {
		noun, pronoun = "messages had", "them"
	}
	return fmt.Sprintf("%d %s no reply when the session ended: %s; send %s again with: op send %s \"…\"\n",
		n, noun, strings.Join(res.UnansweredIDs, ", "), pronoun, target)
}

func KillVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "kill",
		Summary: "end a session and move its folder to ~/.op/trash",
		Usage:   "op kill <session> [--json]",
		Args:    []base.Arg{{Name: "session", Summary: sessions.SessionArg, Required: true}},
		Handler: func(c base.Call) (base.Result, error) {
			t, err := link.ParseSessionTarget(c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			var res session.KillResult
			var worker workerOutcome
			if err := killNode(deps, t, c.Trace, &res, &worker); err != nil {
				return base.Result{}, err
			}
			target := t.String()
			doc := struct {
				session.KillResult
				Target          string      `json:"target"`
				WorkerRemoved   string      `json:"worker_removed,omitempty"`
				WorkerSavedWork string      `json:"worker_saved_work,omitempty"`
				WorkerKept      *workerKept `json:"worker_kept,omitempty"`
			}{KillResult: res, Target: target, WorkerRemoved: worker.removed, WorkerSavedWork: worker.savedWork}
			if worker.kept != "" {
				doc.WorkerKept = &workerKept{t.Host, worker.kept}
			}
			return base.Result{Text: killText(target, res) + worker.text(t.Host), Data: doc}, nil
		},
	}
}

// killNode sends kill.
func killNode(deps base.Deps, t link.SessionTarget, trace string, res *session.KillResult, worker *workerOutcome) error {
	ctx := context.Background()
	conn, err := link.ConnectHost(ctx, deps, t.Host, trace)
	if err != nil {
		var be *base.Error
		if deps.StateDir != "" && t.Host != hosts.Local && errors.As(err, &be) && be.Code == base.CodeNotFound {
			_ = peerworkers.Remove(deps.StateDir, t.Host)
		}
		return err
	}
	defer conn.Close()
	if err := conn.Call(ctx, "kill", session.KillParams{Name: t.Name}, res); err != nil {
		return link.NodeCallError(t.Host, fmt.Errorf("kill: %w", err))
	}
	releaseLocalTopic(deps, t, trace)
	var peerRec peerworkers.Record
	var hasPeerRec bool
	if deps.StateDir != "" && t.Host != hosts.Local {
		if rec, ok, err := peerworkers.Find(deps.StateDir, t.Host); err == nil && ok {
			peerRec, hasPeerRec = rec, true
		}
	}
	return retireEmptyWorker(ctx, deps, conn, t, trace, peerRec, hasPeerRec, worker)
}

type workerKept struct {
	Host   string `json:"host"`
	Reason string `json:"reason"`
}

// workerOutcome is what a kill did to the worker container: removed names the host, kept says why not.
type workerOutcome struct{ removed, kept, savedWork string }

func (w workerOutcome) text(host string) string {
	switch {
	case w.removed != "":
		if w.savedWork != "" {
			return fmt.Sprintf("removed worker %s (saved unpushed work to %s)\n", host, w.savedWork)
		}
		return "removed worker " + host + "\n"
	case w.kept != "":
		return fmt.Sprintf("worker %s kept: %s; remove it with: op container rm %s\n", host, w.kept, host)
	}
	return ""
}

// retireEmptyWorker removes the container of a worker that the kill left with no session,
// either locally or by asking the peer host recorded in peerworkers.
// It never fails the kill on retirement errors: a worker that cannot go is kept and the reason is reported.
// It returns a non-nil error only if removing the peer worker record fails.
func retireEmptyWorker(ctx context.Context, deps base.Deps, conn *client.Conn, t link.SessionTarget, trace string, peerRec peerworkers.Record, hasPeerRec bool, out *workerOutcome) error {
	if t.Host == hosts.Local || deps.StateDir == "" {
		return nil
	}
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return nil
	}
	row, local := file.Find(t.Host)
	isLocalWorker := local && row.Container != nil && row.Container.Worker
	if !isLocalWorker && (!hasPeerRec || peerRec.Node == "") {
		return nil
	}
	var rows session.PsResult
	if err := conn.Call(ctx, "ps", session.PsParams{}, &rows); err != nil || len(rows.Sessions) > 0 {
		return nil
	}
	if isLocalWorker {
		removed, kept, savedWork, err := host.RetireKilledWorker(ctx, deps, t.Host)
		switch {
		case err != nil:
			out.kept = strings.Join(strings.Fields(err.Error()), " ")
		case removed:
			out.removed, out.savedWork = t.Host, savedWork
		default:
			out.kept = kept
		}
		return nil
	}
	var res host.RetireResult
	err = link.CallNode(deps, peerRec.Node, trace, "worker.retire", host.RetireParams{Host: t.Host}, &res)
	if err != nil {
		var perr *protocol.Error
		if !errors.As(err, &perr) || perr.Code != protocol.CodeUnknownMethod {
			out.kept = strings.Join(strings.Fields(err.Error()), " ")
			return nil
		}
	} else if res.Removed {
		out.removed, out.savedWork = t.Host, res.SavedWork
	} else if res.Kept != "" {
		out.kept = res.Kept
		return nil
	}
	if err := peerworkers.Remove(deps.StateDir, t.Host); err != nil {
		return base.Failed("check the peer worker records", "%s was killed, but its container record could not be removed: %v", t, err)
	}
	return nil
}

// releaseLocalTopic tells this node a worker of another host is gone. It is a notice: the topic stays open until an
// explicit close. A refusal (no node) changes nothing.
func releaseLocalTopic(deps base.Deps, t link.SessionTarget, trace string) {
	if t.Host == hosts.Local {
		return
	}
	_ = link.CallNode(deps, hosts.Local, trace, "topic.release", session.TopicParams{Session: t.String()}, &struct{}{})
}

func killText(target string, res session.KillResult) string {
	out := ""
	if res.WasBusy {
		out = fmt.Sprintf("warning: %s was busy", target)
		if res.LastLine != "" {
			out += "; its last line was: " + res.LastLine
		}
		out += "\n"
	}
	out += fmt.Sprintf("%s killed; its folder is now %s\n", target, res.Trash)
	return out
}
