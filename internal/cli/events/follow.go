package events

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"context"
	"encoding/json"
	"errors"
	"fmt"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
)

func LogsVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "logs",
		Summary: "print the node's log lines about a session, and follow new ones",
		Usage:   "op logs <session> [--follow] [--event <op>] [--json]",
		Args:    []base.Arg{{Name: "session", Summary: sessions.SessionArg, Required: true}},
		Flags: []base.Flag{
			{Name: "--follow", Summary: "keep running and print each new line once, across a log rotation; --json then writes one object per line"},
			{Name: "--event", Value: "op", Summary: "the lines whose op is this or starts with this and a dot, such as session.send or session"},
		},
		Handler: logsHandler(deps),
	}
}

func logsHandler(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		t, err := link.ParseSessionTarget(c.Args[0])
		if err != nil {
			return base.Result{}, err
		}
		params := session.LogsParams{Name: t.Name, Event: c.Flags["--event"]}
		_, params.Follow = c.Flags["--follow"]
		conn, err := link.ConnectHost(context.Background(), deps, t.Host, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		defer conn.Close()

		target := t.String()
		lines := []json.RawMessage{}
		var writeErr error
		onEvent := func(raw json.RawMessage) error {
			var ev session.LogsEvent
			if err := json.Unmarshal(raw, &ev); err != nil {
				return fmt.Errorf("decode a logs event: %w", err)
			}
			for _, l := range ev.Lines {
				obj := logObject(l)
				switch {
				case params.Follow && c.JSON:
					writeErr = base.WriteLine(deps, string(obj))
				case c.JSON:
					lines = append(lines, obj)
				default:
					writeErr = base.WriteLine(deps, logText(l))
				}
				if writeErr != nil {
					return writeErr
				}
			}
			return nil
		}
		var res session.LogsResult
		err = conn.Stream(context.Background(), "logs", params, onEvent, &res)
		var perr *protocol.Error
		switch {
		case writeErr != nil:
			return base.Result{}, base.Failed("check where stdout goes", "write to stdout: %v", writeErr)
		case errors.As(err, &perr):
			return base.Result{}, link.NodeCallError(t.Host, err)
		case err != nil && params.Follow:
			return base.Result{}, base.Failed("run: op logs "+target+" --follow", "the node ended the log stream")
		case err != nil:
			return base.Result{}, sessions.StreamError(err, t)
		}
		doc := struct {
			Target string            `json:"target"`
			Lines  []json.RawMessage `json:"lines"`
		}{target, lines}
		return base.Result{Data: doc}, nil
	}
}

// logLine is the part of a node log line that the text form shows.
type logLine struct {
	Time   string `json:"time"`
	Level  string `json:"level"`
	Op     string `json:"op"`
	Status string `json:"status"`
	Msg    string `json:"msg"`
	Error  string `json:"error"`
	Trace  string `json:"trace"`
}

// logObject is the line as a JSON object; a line the node cut to fit a frame is not one, and
// becomes {"raw": "…"}.
func logObject(line string) json.RawMessage {
	var probe map[string]json.RawMessage
	if json.Unmarshal([]byte(line), &probe) == nil {
		return json.RawMessage(line)
	}
	b, _ := json.Marshal(map[string]string{"raw": line})
	return b
}

// logText is "<time> <level> <op> <status> <msg>", then " error=<error>" and " trace=<trace>".
func logText(line string) string {
	var l logLine
	if json.Unmarshal([]byte(line), &l) != nil {
		return line
	}
	out := fmt.Sprintf("%s %s %s %s %s", l.Time, l.Level, l.Op, l.Status, l.Msg)
	if l.Error != "" {
		out += " error=" + l.Error
	}
	if l.Trace != "" {
		out += " trace=" + l.Trace
	}
	return out
}
