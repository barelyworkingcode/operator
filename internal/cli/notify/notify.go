package notify

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/page"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/notify"
	"barelyworkingcode/operator/internal/protocol"
)

const FixHint = "fix ~/.op/notify.json"

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "notify",
		Summary: "send a test, plain or epic notification, and list what the notifier sent",
		Usage:   "op notify test|send|log",
		Subs: []base.Verb{
			{
				Name:    "test",
				Summary: "send one test notification through this node's notifier",
				Usage:   "op notify test [--json]",
				Handler: notifyTest(deps),
			},
			{
				Name:    "send",
				Summary: "send one plain message through this node's notifier",
				Usage:   "op notify send [--class epic] <text> [--json]",
				Flags:   []base.Flag{{Name: "--class", Value: "class", Summary: "message (the default) or epic: the end of a whole epic or pass"}},
				Args:    []base.Arg{{Name: "text", Summary: "the message, up to 500 bytes", Required: true}},
				Handler: notifySend(deps),
			},
			{
				Name:    "log",
				Summary: "print what this node's notifier sent, failed to send or held back, and follow new lines",
				Usage:   "op notify log [--follow] [--json]",
				Flags:   []base.Flag{{Name: "--follow", Summary: "keep running and print each new line once; --json then writes one object per line"}},
				Handler: notifyLog(deps),
			},
		},
	}
}

// sentText is the plain-text answer; a counted APNs send names its devices, and 0 says why.
func sentText(prefix string, res notify.TestResult) string {
	text := fmt.Sprintf("%s %s through %s", prefix, res.Outcome, res.Kind)
	if n := res.APNsDevices; n != nil {
		unit := "devices"
		if *n == 1 {
			unit = "device"
		}
		text += fmt.Sprintf(" to %d %s", *n, unit)
		if *n == 0 {
			text += ": no iPhone is registered; open Operator-iOS on it"
		}
	}
	return text + "\n"
}

func notifyTest(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		var res notify.TestResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "notify.test", struct{}{}, &res); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: sentText("test notification", res), Data: res}, nil
	}
}

func notifySend(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		var res notify.TestResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "notify.send", notify.SendParams{Text: c.Args[0], Class: c.Flags["--class"]}, &res); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: sentText("notification", res), Data: res}, nil
	}
}

func notifyLog(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		_, follow := c.Flags["--follow"]
		conn, err := link.ConnectHost(context.Background(), deps, hosts.Local, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		defer conn.Close()

		entries := []json.RawMessage{}
		var writeErr error
		onEvent := func(raw json.RawMessage) error {
			switch {
			case follow && c.JSON:
				writeErr = base.WriteLine(deps, string(raw))
			case c.JSON:
				entries = append(entries, append(json.RawMessage(nil), raw...))
			default:
				var e notify.Entry
				if err := json.Unmarshal(raw, &e); err != nil {
					return fmt.Errorf("decode a notify log line: %w", err)
				}
				outcome := e.Outcome
				if outcome == notify.OutcomeHeld {
					outcome = "held back (" + e.Class + ")"
				}
				writeErr = base.WriteLine(deps, fmt.Sprintf("%s %s %s", e.Time.Format("2006-01-02T15:04:05Z07:00"), outcome, e.Text))
			}
			return writeErr
		}
		var res notify.LogResult
		err = conn.Stream(context.Background(), "notify.log", notify.LogParams{Follow: follow}, onEvent, &res)
		var perr *protocol.Error
		switch {
		case writeErr != nil:
			return base.Result{}, base.Failed("check where stdout goes", "write to stdout: %v", writeErr)
		case errors.As(err, &perr):
			return base.Result{}, link.NodeCallError(hosts.Local, err)
		case err != nil:
			return base.Result{}, base.Failed("run: op notify log", "the node ended the notify log stream%s", base.ErrSuffix(err))
		}
		return base.Result{Data: struct {
			Notifications []json.RawMessage `json:"notifications"`
		}{entries}}, nil
	}
}

// Prepare is op node up --notify before the node starts: it checks notify.json and builds its notifier, and
// writes the default when none exists.
func Prepare(deps base.Deps) error {
	cfg, ok, err := notify.LoadConfig(deps.StateDir)
	if err != nil {
		return base.Usage(FixHint, "%v", err)
	}
	if !ok {
		cfg = notify.Default()
	}
	if _, err := notify.New(cfg, deps.Secrets, page.Base(nil), nil, nil); err != nil {
		var be *notify.BuildError
		if errors.As(err, &be) {
			return base.Failed(be.Hint, "%s", be.Message)
		}
		return base.Failed(FixHint, "%v", err)
	}
	if ok {
		return nil
	}
	if err := notify.SaveConfig(deps.StateDir, cfg); err != nil {
		return base.Failed("check the permissions of ~/.op", "%v", err)
	}
	return nil
}

func Configured(deps base.Deps) bool {
	_, err := os.Stat(notify.ConfigPath(deps.StateDir))
	return err == nil
}

// Start asks the running node to be the notifier, and warns on stderr for each other notifier.
func Start(deps base.Deps, c base.Call) (notify.StartResult, string, error) {
	var res notify.StartResult
	if err := link.CallNode(deps, hosts.Local, c.Trace, "notify.start", struct{}{}, &res); err != nil {
		return res, "", err
	}
	for _, name := range res.AlsoNotifying {
		fmt.Fprintf(os.Stderr, "warning: %s is also a notifier; you may be told twice\n", name)
	}
	return res, fmt.Sprintf("notifier: %s, following: %s\n", res.Kind, strings.Join(res.Nodes, ", ")), nil
}
