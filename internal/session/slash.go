package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// markerType is the out.jsonl line the node writes before it sends a slash command.
const markerType = "op_command"

const (
	reasonCommand = "command"
	reasonClear   = "clear"
)

var ErrNotIdle = errors.New("the session is not idle")

// commander is a Running that takes a slash command: the headless harness. A terminal does not,
// so it stays out of the Running interface that every runner implements.
type commander interface {
	Command(ctx context.Context, text, trace string) (Receipt, error)
}

type SlashParams struct {
	Name    string `json:"name"`
	Command string `json:"command,omitempty"` // "/clear" or "clear"; the node strips one leading "/"
	Args    string `json:"args,omitempty"`    // the rest of the line, not split
	List    bool   `json:"list,omitempty"`    // true: answer the table, run nothing
	// OwnerStop is set by the page relay for the passkey-signed owner; the node honours it only from the page channel.
	OwnerStop bool `json:"owner_stop,omitempty"`
}

type SlashResult struct {
	Name        string                 `json:"name"`
	Command     string                 `json:"command,omitempty"`
	StateBefore State                  `json:"state_before,omitempty"`
	StateAfter  State                  `json:"state_after,omitempty"`
	Adapter     string                 `json:"adapter"`
	Commands    []adapter.SlashCommand `json:"commands"`
	Reported    []string               `json:"reported,omitempty"`
	Cancel      *CancelResult          `json:"cancel,omitempty"` // for /cancel
}

// runOpSlash runs one of op's commands as its verb, with the caller's role. /cancel and /stop need
// no idle session. /cancel does not wait, so the page's message box stays live.
func (m *Manager) runOpSlash(ctx context.Context, req serve.Request, rec *Record, res SlashResult, name, args string, ownerStop bool) (any, error) {
	if err := checkSlash(nil, opSlash, name, args, "local/"+rec.Name()); err != nil {
		return nil, err
	}
	res.Command, res.StateBefore = "/"+name, rec.Status().State
	switch name {
	case "cancel":
		params, _ := json.Marshal(CancelParams{Name: rec.Name(), Wait: new(false)})
		req.Params = params
		out, err := m.cancel(ctx, req)
		if err != nil {
			return nil, err
		}
		cr := out.(CancelResult)
		res.Cancel = &cr
	case "stop":
		if _, err := m.stopSession(ctx, rec.Name(), req.Trace); err != nil {
			return nil, err
		}
	case "name":
		if _, err := m.renameSession(req, rec.Name(), args); err != nil {
			return nil, err
		}
	}
	res.StateAfter = rec.Status().State
	return res, nil
}

// opSlash is op's own commands. They are checked before the terminal and Slasher gates, so every
// session takes them, and each runs as the verb it stands for.
var opSlash = []adapter.SlashCommand{
	{Name: "cancel", Args: "none", Summary: "interrupt the current turn; the session keeps running", Source: "op"},
	{Name: "name", Args: "required", Arg: "title", Summary: "rename this session", Source: "op"},
	{Name: "stop", Args: "none", Summary: "end the session and what it started; op resume brings it back", Source: "op"},
}

func isOpSlash(name string) bool {
	return slices.ContainsFunc(opSlash, func(c adapter.SlashCommand) bool { return c.Name == name })
}

// slashTable is what a session lists: op's rows first, then the tool's. A terminal session, or one whose
// tool cannot be interrupted, has no /cancel, since that would fail; a tool with no table adds nothing.
func slashTable(rec *Record, a adapter.Adapter) []adapter.SlashCommand {
	var table []adapter.SlashCommand
	_, interrupts := a.(adapter.Interrupter)
	for _, c := range opSlash {
		if c.Name == "cancel" && (isTerminalSession(rec) || !interrupts) {
			continue
		}
		table = append(table, c)
	}
	if s, ok := a.(adapter.Slasher); ok && !isTerminalSession(rec) {
		table = append(table, s.SlashCommands()...)
	}
	return table
}

func (m *Manager) slash(ctx context.Context, req serve.Request) (any, error) {
	var p SlashParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`slash params are {"name", "command", "args", "list"}`)
	}
	rec, run, err := m.Lookup(p.Name)
	if err != nil {
		return nil, err
	}
	target := "local/" + p.Name
	a, err := adapterOf(rec)
	if err != nil {
		return nil, err
	}
	res := SlashResult{Name: p.Name, Adapter: a.Name(), Commands: slashTable(rec, a), Reported: rec.Status().SlashCommands}
	if p.List {
		return res, nil
	}
	name, args := protocol.SlashVerb(p.Command), strings.TrimSpace(p.Args)
	if isOpSlash(name) {
		return m.runOpSlash(ctx, req, rec, res, name, args, p.OwnerStop)
	}
	if isTerminalSession(rec) {
		return nil, &protocol.Error{
			Code: protocol.CodeFailed, Message: target + " is a terminal session; it has no slash commands",
			Hint: "type in it: op attach " + target,
		}
	}
	slasher, ok := a.(adapter.Slasher)
	if !ok {
		return nil, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("%s sessions have no slash commands", a.Name()),
			Hint: fmt.Sprintf(`op send %s "..."`, target),
		}
	}
	table := slasher.SlashCommands()
	if err := checkSlash(a, table, name, args, target); err != nil {
		return nil, err
	}
	text := "/" + name
	if args != "" {
		text += " " + args
	}
	if err := CheckMessage(p.Name, text); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: err.Error(), Hint: "shorten the arguments"}
	}
	if state, reason, gone := ended(rec); gone {
		return nil, notRunning(rec, state, reason)
	}
	c, ok := run.(commander)
	if !ok {
		return nil, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("session %s has no running harness", target), Hint: "run: op ps",
		}
	}
	if state := rec.Status().State; state != Idle {
		return nil, notIdle(target, name, state)
	}
	if name == "clear" && a.Caps().ClearByRestart {
		before, err := m.clearByRestart(ctx, p.Name, req.Trace, false)
		if err != nil {
			return nil, err
		}
		res.Command, res.StateBefore, res.StateAfter = "/clear", before, rec.Status().State
		m.log(p.Name, "session.slash", "info", fmt.Sprintf("/clear restarted %s", p.Name), req.Trace, nil)
		return res, nil
	}
	receipt, err := c.Command(ctx, text, req.Trace)
	switch {
	case errors.Is(err, ErrNotIdle), errors.Is(err, ErrAttached):
		return nil, notIdle(target, name, rec.Status().State)
	case errors.Is(err, ErrNotRunning):
		st := rec.Status()
		return nil, notRunning(rec, st.State, st.Reason)
	case err != nil:
		return nil, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("session %s did not take /%s: %v", target, name, err), Hint: "run: op ps",
		}
	}
	m.log(p.Name, "session.slash", "info", fmt.Sprintf("/%s sent to %s", name, p.Name), req.Trace, nil)
	res.Command, res.StateBefore, res.StateAfter = "/"+name, receipt.Before, receipt.After
	return res, nil
}

func checkSlash(a adapter.Adapter, table []adapter.SlashCommand, name, args, target string) error {
	supported := make([]string, len(table))
	for i, c := range table {
		supported[i] = c.Usage()
	}
	bad := func(format string, a ...any) error {
		return &protocol.Error{
			Code: protocol.CodeBadParams, Message: fmt.Sprintf(format, a...), Hint: "supported: " + strings.Join(supported, ", "),
		}
	}
	i := slices.IndexFunc(table, func(c adapter.SlashCommand) bool { return c.Name == name })
	if i < 0 {
		return bad("unknown slash command %q for %s", "/"+name, target)
	}
	switch cmd := table[i]; {
	case cmd.Args == "required" && args == "":
		return bad("/%s needs an argument: %s", name, cmd.Usage())
	case cmd.Args == "none" && args != "":
		return bad("/%s takes no arguments", name)
	case name == "model":
		if err := ValidModel(args); err != nil {
			return bad("%v", err)
		}
	case name == "effort":
		if lv := a.Caps().EffortLevels; lv != nil && !slices.Contains(lv, args) {
			return bad("effort %q is not a level of %s; it takes: %s", args, a.Name(), strings.Join(lv, " "))
		}
	}
	return nil
}

func notIdle(target, name string, state State) error {
	return &protocol.Error{
		Code:    protocol.CodeFailed,
		Message: fmt.Sprintf("session %s is %s, so /%s was not sent", target, state, name),
		Hint:    "wait for the turn: op wait " + target,
	}
}

// Command writes a slash command as the harness's bare first text. The session goes busy before
// the write, so a fast result cannot arrive ahead of the state it settles. The marker goes into
// out.jsonl first, under the send lock, so it precedes anything the command makes the harness say.
func (p *proc) Command(ctx context.Context, text, trace string) (Receipt, error) {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()

	setter := p.a.Caps().SetEffort
	setsEffort := setter != nil
	level := ""
	if v, ok := strings.CutPrefix(text, "/effort "); ok {
		level = v
	}
	setsEffort = setsEffort && level != ""
	if text != "/clear" && !setsEffort {
		if _, err := p.coldClear(ctx, -1); err != nil {
			return Receipt{}, err
		}
	}

	p.mu.Lock()
	select {
	case <-p.exited:
		p.mu.Unlock()
		return Receipt{}, ErrNotRunning
	default:
	}
	if p.held {
		p.mu.Unlock()
		return Receipt{}, ErrAttached
	}
	before := p.rec.Status().State
	if before != Idle {
		p.mu.Unlock()
		return Receipt{}, ErrNotIdle
	}
	prevEffort := p.rec.Status().Effort
	if setsEffort {
		// The harness runs the change itself, so op writes the marker and keeps the session idle.
		p.mu.Unlock()
		return p.setEffort(setter, level, trace, before)
	}
	err := p.rec.Update(Event{Kind: EventState, State: Busy, Reason: reasonCommand, Trace: trace}, func(s *Status) {
		s.State, s.Reason = Busy, reasonCommand
		if level != "" {
			s.Effort = level
		}
	})
	if err == nil {
		p.inTurn = true
	}
	p.refreshStall()
	p.mu.Unlock()
	if err != nil {
		return Receipt{}, err
	}

	command, _, _ := strings.Cut(text, " ")
	marker, _ := json.Marshal(map[string]string{"type": markerType, "command": command, "at": time.Now().UTC().Format(time.RFC3339Nano)})
	err = p.rec.AppendOut(marker)
	if err == nil {
		_, err = p.stdin.Write(p.a.Message(text))
	}
	if err != nil {
		p.mu.Lock()
		p.inTurn = false
		_, _ = p.rec.settle(func(s Status) bool { return s.State == Busy && s.Reason == reasonCommand }, "command_failed", trace, 0, nil)
		if level != "" {
			_ = p.rec.Update(Event{}, func(s *Status) { s.Effort = prevEffort })
		}
		p.refreshStall()
		p.mu.Unlock()
		return Receipt{}, fmt.Errorf("write to the harness of %s: %w", p.rec.Name(), err)
	}
	return Receipt{ReceivedAt: time.Now().UTC(), Before: before, After: Busy}, nil
}

// setEffort is /effort for an adapter that sends the level with each turn: the marker and the new
// level, with nothing written to the harness. The caller holds sendMu and no other lock.
func (p *proc) setEffort(setter func(string), level, trace string, before State) (Receipt, error) {
	marker, _ := json.Marshal(map[string]string{"type": markerType, "command": "/effort", "at": time.Now().UTC().Format(time.RFC3339Nano)})
	if err := p.rec.AppendOut(marker); err != nil {
		return Receipt{}, fmt.Errorf("write to the log of %s: %w", p.rec.Name(), err)
	}
	if err := p.rec.Update(Event{}, func(s *Status) { s.Effort = level }); err != nil {
		return Receipt{}, err
	}
	setter(level)
	return Receipt{ReceivedAt: time.Now().UTC(), Before: before, After: before}, nil
}

// clearByRestart is /clear for a harness that refuses it on its input: the node ends the idle harness and
// starts it again on a new conversation. The name, folder, transcript and instructions stay.
func (m *Manager) clearByRestart(ctx context.Context, name, trace string, cold bool) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.entry(name)
	if err != nil {
		return "", err
	}
	rec := e.rec
	if state, reason, gone := ended(rec); gone || e.run == nil {
		return "", notRunning(rec, state, reason)
	}
	a, err := adapterOf(rec)
	if err != nil {
		return "", err
	}
	before := rec.Status().State
	held, err := e.run.Hold(trace)
	if err != nil {
		return "", failed(err)
	}
	if !held {
		return "", notIdle("local/"+name, "clear", rec.Status().State)
	}
	if err := e.run.Release(ctx); err != nil {
		return "", failed(err)
	}
	marker, _ := json.Marshal(map[string]string{"type": markerType, "command": "/clear", "at": time.Now().UTC().Format(time.RFC3339Nano)})
	if err := rec.AppendOut(marker); err != nil {
		m.log(name, "session.slash", "error", "cannot write the /clear marker of "+name, trace, err)
	}
	if err := rec.setConversation(""); err != nil {
		m.log(name, "session.slash", "error", "cannot forget the conversation of "+name, trace, err)
	}
	at := time.Now().UTC()
	if err := rec.Update(Event{}, func(s *Status) {
		s.Context, s.Cache = nil, nil
		if cold {
			s.ColdClearAt = &at
		}
	}); err != nil {
		m.log(name, "session.slash", "error", "cannot reset the context of "+name, trace, err)
	}
	if err := m.restartHeadless(ctx, e, a, false, false); err != nil {
		return "", err
	}
	_, _ = rec.settle(func(s Status) bool { return s.State == Attached }, reasonClear, trace, 0, nil)
	if cold {
		m.log(name, "session.cold_restart", "info", fmt.Sprintf("session %s cleared: idle past its prompt cache (restarted)", name), trace, nil)
	}
	rested(e.run)
	m.drainInbox(ctx, rec, e.run, trace)
	return before, nil
}
