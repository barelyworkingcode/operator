package cron

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// stopTimeout bounds the stop of a prompt run's session.
const stopTimeout = 30 * time.Second

// maxPromptRun ends a prompt run that hangs, in time for the next minute of a daily schedule.
const maxPromptRun = 12 * time.Hour

// Exec runs a schedule's target by running op itself as a child, so a run starts sessions and sends messages through
// the same doors as a person at a shell.
type Exec struct {
	Op  string   // the op executable
	Env []string // the child's environment
}

// Run executes the target and says how it went.
func (e Exec) Run(ctx context.Context, s Schedule) Run {
	if s.Script != "" {
		return e.script(ctx, s)
	}
	ctx, cancel := context.WithTimeout(ctx, maxPromptRun)
	defer cancel()
	var run Run
	if s.Project == "" {
		run = outcome(e.op(ctx, "send", "chief", "--json", "--", s.Prompt))
	} else {
		run = e.project(ctx, s)
	}
	if run.Result == ResultFailed && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		run.Error = fmt.Sprintf("the run passed %s: %s", maxPromptRun, run.Error)
	}
	return run
}

// Notice sends the chief one message for a failed run: the schedule, the run id and the reason, never output. A
// notice that cannot be sent leaves the failure in the run record.
func (e Exec) Notice(ctx context.Context, s Schedule, r Run) {
	msg := fmt.Sprintf("schedule %s run %d failed: %s; read: op schedule ls %s", s.Name, r.ID, r.Error, s.Name)
	_, _ = e.op(ctx, "send", "chief", "--", msg)
}

func outcome(_ []byte, err error) Run {
	if err != nil {
		return Run{Result: ResultFailed, Error: err.Error()}
	}
	return Run{Result: ResultOK}
}

// op runs one op command and returns its stdout. A failed command's error is the reason op gave in its --json
// error, else the exit status.
func (e Exec) op(ctx context.Context, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, e.Op, args...)
	c.Env = e.Env
	out, err := c.Output()
	var reason struct {
		Error string `json:"error"`
	}
	if err != nil && json.Unmarshal(out, &reason) == nil && reason.Error != "" {
		err = errors.New(reason.Error)
	}
	return out, err
}

// project starts the project's tool with the prompt, waits for the turn to end and stops the session.
func (e Exec) project(ctx context.Context, s Schedule) Run {
	args := []string{"project", "launch", s.Project}
	if s.Tool != "" {
		node, project := "local", s.Project
		if n, p, ok := strings.Cut(s.Project, "/"); ok {
			node, project = n, p
		}
		args = []string{"start", node, s.Tool, "--project", project}
	}
	if s.Model != "" {
		args = append(args, "--model", s.Model)
	}
	if s.Effort != "" {
		args = append(args, "--effort", s.Effort)
	}
	out, err := e.op(ctx, append(args, "--json", "--", s.Prompt)...)
	var started struct {
		Target string `json:"target"`
	}
	if err == nil {
		if err = json.Unmarshal(out, &started); err == nil && started.Target == "" {
			err = errors.New("the start named no session")
		}
	}
	if err != nil {
		return Run{Result: ResultFailed, Error: err.Error()}
	}
	run := outcome(e.op(ctx, "wait", started.Target, "--json"))
	run.Session = started.Target
	if run.Error != "" {
		run.Error = "wait " + started.Target + ": " + run.Error
	}
	// The stop outlives a cancelled run, so a node shutdown leaves no live session behind.
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	if _, err := e.op(stopCtx, "stop", started.Target, "--json"); err != nil {
		run.Result, run.Error = ResultFailed, strings.TrimPrefix(run.Error+"; stop "+started.Target+": "+err.Error(), "; ")
	}
	return run
}

// script runs the script with sh in the user's home folder.
func (e Exec) script(ctx context.Context, s Schedule) Run {
	c := exec.CommandContext(ctx, "sh", "-c", s.Script)
	c.Env = e.Env
	c.Dir, _ = os.UserHomeDir()
	run := outcome(nil, c.Run())
	if c.ProcessState != nil {
		code := c.ProcessState.ExitCode()
		run.ExitCode = &code
	}
	return run
}
