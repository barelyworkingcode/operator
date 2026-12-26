package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"barelyworkingcode/operator/internal/hosts"
	osproc "barelyworkingcode/operator/internal/proc"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/workers"
)

// maxUnansweredIDs bounds the resume answer to one frame.
const maxUnansweredIDs = 100

type ResumeParams struct {
	Name          string        `json:"name"`
	Secrets       []Secret      `json:"secrets,omitempty"`
	ConfigSecrets *[]Secret     `json:"config_secrets,omitempty"`
	ConfigValues  []ConfigValue `json:"config_values,omitempty"`
}

type ResumeResult struct {
	Name          string   `json:"name"`
	SessionID     string   `json:"session_id"`
	State         State    `json:"state"`
	Reason        string   `json:"reason"`
	Dir           string   `json:"dir"`
	Title         string   `json:"title"`
	UnansweredIDs []string `json:"unanswered_ids"`
	HeldIDs       []string `json:"held_ids,omitempty"` // inbox messages delivered after the resume, oldest first
}

// resume starts the harness of an ended session on the conversation it had. It sends nothing
// again: the messages that had no reply are named, and the caller decides.
//
// The whole call runs under the Manager lock, so two resumes of one name never start two
// harnesses, and a kill or a stop of the name waits until the new state is on disk.
func (m *Manager) resume(ctx context.Context, req serve.Request) (any, error) {
	if err := checkConfigSecretPresence(req.Caller, req.Params); err != nil {
		return nil, err
	}
	var p ResumeParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`resume params are {"name"}`)
	}
	if ValidName(p.Name) != nil {
		return nil, notFound(p.Name)
	}
	if err := checkConfigSecrets(p.ConfigSecrets); err != nil {
		return nil, err
	}
	if err := checkSecrets(p.Secrets); err != nil {
		return nil, err
	}
	// The chief node is asked before the lock is taken: the question may wait on a peer.
	if rec, _, err := m.Lookup(p.Name); err == nil && rec.Meta().Role == SessionRoleChief && rec.Meta().LeadOf == "" {
		if perr := m.chiefNodeRefusal(ctx); perr != nil {
			return nil, perr
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "the node is shutting down", Hint: "run the command again"}
	}
	e, err := m.entry(p.Name)
	if err != nil {
		return nil, err
	}
	rec, prev := e.rec, e.rec.Status()
	if isTerminalSession(rec) {
		return nil, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: fmt.Sprintf("local/%s is a terminal session; it cannot be resumed", p.Name),
			Hint:    startNewHint,
		}
	}
	if perr := stillRunning(e, prev); perr != nil {
		return nil, perr
	}
	if rec.Meta().Role == SessionRoleChief {
		if lead := rec.Meta().LeadOf; lead != "" {
			if err := m.checkLeadResumeLocked(req.Caller, lead); err != nil {
				return nil, err
			}
		} else if holder := m.liveChiefLocked(); holder != nil {
			return nil, chiefHeld(holder, rec)
		}
	} else {
		mode, err := workers.Read(filepath.Dir(m.root))
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "on the chief: op node set <name> --isolation host|container|vm --offers container=<engine>"}
		}
		if mode.Contained() {
			meta := rec.Meta()
			return nil, &protocol.Error{
				Code:    protocol.CodeFailed,
				Message: fmt.Sprintf("local/%s ran on this node's host; this node runs workers in containers", p.Name),
				Hint:    fmt.Sprintf("start a new session: op start local %s --dir %s", meta.Tool, meta.Dir),
			}
		}
	}
	a, err := adapterOf(rec)
	if err != nil {
		return nil, err
	}
	ids, err := unansweredIDs(rec)
	if err != nil {
		return nil, readFailed(rec, err)
	}
	// The recorded snapshot, never the store (D15). A damaged record refuses the resume: a session that
	// lost its agent silently would run a different role.
	if _, err := loadAgent(rec.Dir()); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "start a new session: the recorded agent of " + p.Name + " cannot be read"}
	}

	var bound []Secret
	if name := rec.Meta().Project; name != "" {
		if m.containerProjectGone(name) {
			bound = slices.Clone(e.secrets)
		} else {
			if err := m.heldProject(p.Name, name); err != nil {
				return nil, err
			}
			if bound, err = m.resumeSecrets(name); err != nil {
				return nil, err
			}
		}
	}

	meta := rec.Meta()
	if p.ConfigValues != nil && meta.Project != "" {
		return nil, badParams("config_values cannot accompany a project resume")
	}
	var configSecrets []Secret
	if p.ConfigValues == nil && p.ConfigSecrets == nil && m.containerToolGone(meta.Tool) {
		configSecrets = e.configSecrets
	} else if configSecrets, err = m.resolveConfigSecrets(req.Caller, meta.Tool, meta.Config, meta.Project, p.ConfigValues, p.ConfigSecrets); err != nil {
		return nil, err
	}
	err = rec.Update(Event{Kind: EventState, State: Starting, Reason: "resume", Trace: req.Trace}, func(s *Status) {
		s.State, s.Reason, s.ExitCode, s.Unanswered = Starting, "resume", nil, 0
	})
	if err != nil {
		// The state may be on disk although the event was not appended; put the ended state back.
		m.log(p.Name, "session.resume", "error", "session "+p.Name+" did not resume", req.Trace, err)
		restoreEnded(rec, prev, req.Trace)
		return nil, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: fmt.Sprintf("cannot record the resume of local/%s: %v", p.Name, err),
			Hint:    fmt.Sprintf("make %s writable, then run: op resume local/%s", rec.Dir(), p.Name),
		}
	}
	var secrets []Secret
	if meta.Project != "" {
		secrets = bound
	} else {
		secrets = m.launchSecrets(req.Caller, p.Secrets)
		if len(secrets) == 0 {
			secrets = e.secrets
		}
		// A resume with no client to send them (the page, the node's own after a restart) reads the local host's
		// bound secrets from this node's store, as it already reads the configuration's. The tailnet never gets them.
		if len(secrets) == 0 && req.Caller.Carrier != protocol.CarrierTailnet {
			if secrets, err = m.localBoundSecrets(); err != nil {
				restoreEnded(rec, prev, req.Trace)
				return nil, err
			}
		}
	}
	baseSecrets := secrets
	secrets, err = mergeConfigSecrets(secrets, configSecrets)
	if err != nil {
		restoreEnded(rec, prev, req.Trace)
		return nil, err
	}
	run, err := m.runner.Start(ctx, rec, a, rec.resumable(), secrets)
	if err != nil {
		m.log(p.Name, "session.resume", "error", "session "+p.Name+" did not resume", req.Trace, err)
		restoreEnded(rec, prev, req.Trace)
		var perr *protocol.Error
		if errors.As(err, &perr) {
			return nil, perr
		}
		return nil, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: fmt.Sprintf("cannot start %s: %v", meta.Path, err),
			Hint:    fmt.Sprintf("fix %s, then run: op resume local/%s", meta.Path, p.Name),
		}
	}
	e.run = run
	e.secrets = baseSecrets
	e.configSecrets = configSecrets
	select {
	case <-run.Done():
		return nil, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: fmt.Sprintf("the harness of session local/%s ended as it resumed", p.Name),
			Hint:    fmt.Sprintf("see %s, then run: op resume local/%s", rec.ErrLogPath(), p.Name),
		}
	default:
	}
	_, err = rec.settle(func(s Status) bool { return s.State == Starting }, "ready", req.Trace, 0, nil)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "run: op stop local/" + p.Name}
	}
	rested(run)
	held := m.drainInbox(ctx, rec, run, req.Trace)
	m.log(p.Name, "session.resume", "info", fmt.Sprintf("session %s resumed", p.Name), req.Trace, nil)
	m.logSecrets(p.Name, secrets, req.Trace)
	st := rec.Status()
	return ResumeResult{
		Name: p.Name, SessionID: meta.SessionID, State: st.State, Reason: st.Reason, Dir: meta.Dir,
		Title: st.Title, UnansweredIDs: ids, HeldIDs: held,
	}, nil
}

// containerToolGone is true on a worker container node for a tool it does not record: the start delivered the
// configuration and the node keeps its secrets in memory, since a contained start records no tool.
func (m *Manager) containerToolGone(tool string) bool {
	if os.Getenv("OP_CONTAINER") != "1" {
		return false
	}
	_, err := m.recordedTool(tool, "")
	var perr *protocol.Error
	return errors.As(err, &perr) && perr.Code == protocol.CodeNotFound
}

// containerProjectGone is true on a worker container node for a project it does not hold: the start delivered the
// project's bindings and the node keeps them in memory, since a container node holds no projects.json.
func (m *Manager) containerProjectGone(name string) bool {
	if os.Getenv("OP_CONTAINER") != "1" {
		return false
	}
	_, err := m.loadProject(name)
	var perr *protocol.Error
	return errors.As(err, &perr) && perr.Code == protocol.CodeNotFound
}

// heldProject is nil when this node's projects.json holds the project and runs it on the node itself. A session launched for a
// project this node does not hold, such as one in a container, is not resumed: the launch is the door.
func (m *Manager) heldProject(session, name string) error {
	proj, err := m.loadProject(name)
	var perr *protocol.Error
	if errors.As(err, &perr) && perr.Code == protocol.CodeNotFound {
		return &protocol.Error{Code: protocol.CodeNotFound,
			Message: fmt.Sprintf("session %s was launched for project %s, which node %s does not hold", session, name, m.nodeName()),
			Hint:    "launch the project again: op project launch " + name}
	}
	if err == nil && proj.Host != "" {
		return &protocol.Error{Code: protocol.CodeNotFound,
			Message: fmt.Sprintf("session %s was launched for project %s, which runs in a container on host %s", session, name, proj.Host),
			Hint:    "launch the project again: op project launch " + name}
	}
	return err
}

// restoreEnded puts back the ended state a resume found: the earlier state, exit code and
// unanswered count, with reason resume_failed. It is best effort; the caller already has an error.
func restoreEnded(rec *Record, prev Status, trace string) {
	_ = rec.Update(Event{Kind: EventState, State: prev.State, Reason: "resume_failed", Trace: trace, ExitCode: prev.ExitCode},
		func(s *Status) {
			s.State, s.Reason, s.ExitCode, s.Unanswered = prev.State, "resume_failed", prev.ExitCode, prev.Unanswered
		})
}

// isLiveRun reports whether st is not ended or run has not finished yet.
func isLiveRun(run Running, st Status) bool {
	if !st.State.Ended() {
		return true
	}
	if run == nil {
		return false
	}
	select {
	case <-run.Done():
		return false
	default:
		return true
	}
}

// stillRunning is the session_running answer, or nil when nothing of the session runs. A
// harness that an earlier node left, and that recovery could not end, counts as running.
func stillRunning(e *entry, st Status) *protocol.Error {
	name := e.rec.Name()
	target := "local/" + name
	if isLiveRun(e.run, st) {
		return &protocol.Error{
			Code:    protocol.CodeSessionRunning,
			Message: fmt.Sprintf("session %s is %s (%s), so it is not resumed", target, st.State, st.Reason),
			Hint:    fmt.Sprintf(`it is running: op send %s "…", or op stop %s first`, target, target),
		}
	}
	if leftoverRuns(st) {
		return &protocol.Error{
			Code:    protocol.CodeSessionRunning,
			Message: fmt.Sprintf("session %s is %s (%s), but its harness, pid %d, still runs, so it is not resumed", target, st.State, st.Reason, st.PID),
			Hint:    "the harness of the earlier node still runs; run: op node down, then op node up, then op resume " + target,
		}
	}
	return nil
}

// leftoverRuns is true when the process the state file records is still that harness: same
// start time and command line, as recovery checks.
func leftoverRuns(st Status) bool {
	if st.PID <= 1 || st.ProcStart == "" || st.Cmdline == "" {
		return false
	}
	got, err := osproc.Read(st.PID)
	return err == nil && got.Start == st.ProcStart && got.Cmdline == st.Cmdline
}

// unansweredIDs are the messages recorded after the last idle state: the harness took them and
// the session ended before it answered. At most the newest maxUnansweredIDs.
func unansweredIDs(rec *Record) ([]string, error) {
	raw, _, err := readLines(filepath.Join(rec.Dir(), eventsFile), 0)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ids := []string{}
	for _, line := range raw {
		var ev Event
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch {
		case ev.Kind == EventState && (ev.State == Idle || ev.State == NeedsYou):
			ids = ids[:0]
		case ev.Kind == EventMessage && ev.MessageID != "":
			ids = append(ids, ev.MessageID)
		}
	}
	if len(ids) > maxUnansweredIDs {
		ids = ids[len(ids)-maxUnansweredIDs:]
	}
	return ids, nil
}

// localBoundSecrets reads the values of the secrets bound to the local host, as op start sends them with a start.
func (m *Manager) localBoundSecrets() ([]Secret, error) {
	file, err := hosts.Load(filepath.Dir(m.root))
	if err != nil {
		return nil, failed(err)
	}
	h, ok := file.Find(hosts.Local)
	if !ok || len(h.Secrets) == 0 {
		return nil, nil
	}
	if m.store == nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node has no secret store"}
	}
	var out []Secret
	for _, b := range h.Secrets {
		v, err := m.store.Get(b.Name)
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("cannot read secret %s bound to the local host", b.Name), Hint: "op secret add " + b.Name}
		}
		out = append(out, Secret{Name: b.Name, Deliver: b.Deliver, Env: b.Env, Value: v})
	}
	return out, nil
}
