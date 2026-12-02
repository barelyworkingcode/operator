package nodeupgrade

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/protocol"
)

func RestartVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "restart",
		Summary: "restart the node of this machine and return when it answers; roll back if it does not",
		Usage:   "op node restart [--live] [--force] [--json]",
		Flags: []base.Flag{
			{Name: "--live", Summary: "restart the live node, the one whose state folder is your own ~/.op; run it only after the owner agrees"},
			{Name: "--force", Summary: "restart although sessions are working or waiting on you, or questions are open; they end exited (restart)"},
		},
		Handler: nodeRestart(deps),
	}
}

func nodeRestart(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		host := hosts.Local
		ctx := context.Background()
		conn, err := link.ConnectHost(ctx, deps, host, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		defer closeAsync(conn)
		_, live := c.Flags["--live"]
		if err := link.RefuseTestLLM(deps, live); err != nil {
			return base.Result{}, err
		}
		if live {
			if err := link.AllowSensitive(deps, c, "op node restart --live"); err != nil {
				return base.Result{}, err
			}
		}
		_, force := c.Flags["--force"]
		params := node.RestartParams{Live: live, Force: force}
		if params.ID, err = node.NewUpgradeID(); err != nil {
			return base.Result{}, err
		}
		stream, err := conn.OpenBytes(ctx, "node.restart", params)
		if err != nil {
			return base.Result{}, link.NodeCallError(host, err)
		}
		// The node needs no data: it may answer and close before this end is written, so the
		// frames below decide the outcome, not this write.
		_ = stream.End()
		swapID, perr, _, silent := awaitSwap(ctx, deps, host, c.Trace, params.ID, stream, noSend())
		if perr != nil {
			return restartRefused(c, host, perr)
		}
		if silent {
			return base.Result{}, silentSwap(host)
		}
		if swapID == "" {
			return base.Result{}, base.Failed("run: op ps", "the node closed the connection before it restarted; nothing changed")
		}
		closeAsync(conn)
		rec, newConn, release, err := awaitUpgrade(ctx, deps, host, c.Trace, swapID, conn.Hello.OpVersion, conn.Hello.OpVersion)
		if err != nil {
			return base.Result{}, err
		}
		defer release()
		if newConn != nil {
			defer newConn.Close()
		}
		return restartResult(c, host, rec)
	}
}

var (
	busyItem      = regexp.MustCompile(`([^\s,:]+) \(([a-z-]+)\)`)
	openQuestions = regexp.MustCompile(`(\d+) open questions`)
)

// restartRefused turns the node's refusal into the document of the contract when --json is set.
func restartRefused(c base.Call, host string, perr *protocol.Error) (base.Result, error) {
	if perr == nil {
		return base.Result{}, base.Failed("run: op help node restart", "the node answered node.restart with an error that has no body")
	}
	if !c.JSON {
		return base.Result{}, link.NodeCallError(host, perr)
	}
	doc := map[string]any{"host": host, "reason": perr.Message, "busy": []map[string]string{}, "questions": 0}
	switch {
	case perr.Code == protocol.CodeBadParams && strings.HasPrefix(perr.Message, "this is the live node"):
		doc["outcome"] = "refused_live"
		return base.Result{Data: doc, Exit: base.CodeUsage}, nil
	case perr.Code == protocol.CodeFailed && strings.Contains(perr.Message, " sessions are busy"):
		busy := []map[string]string{}
		for _, m := range busyItem.FindAllStringSubmatch(perr.Message, -1) {
			busy = append(busy, map[string]string{"name": m[1], "state": m[2]})
		}
		q := 0
		if m := openQuestions.FindStringSubmatch(perr.Message); m != nil {
			q, _ = strconv.Atoi(m[1])
		}
		doc["outcome"], doc["busy"], doc["questions"] = "busy", busy, q
		return base.Result{Data: doc, Exit: base.CodeFailed}, nil
	}
	return base.Result{}, link.NodeCallError(host, perr)
}

func restartResult(c base.Call, host string, rec node.UpgradeRecord) (base.Result, error) {
	doc := map[string]any{
		"host": host, "outcome": "restarted", "op_version": rec.To, "sessions_stopped": rec.SessionsStopped,
		"busy": []map[string]string{}, "questions": 0, "reason": "", "log_tail": []string{},
	}
	if rec.Outcome != node.OutcomeRolledBack {
		return base.Result{
			Text: fmt.Sprintf("restarted %s, %s, %d sessions ended\n", host, rec.To, rec.SessionsStopped),
			Data: doc,
		}, nil
	}
	tail := rec.LogTail
	if tail == nil {
		tail = []string{}
	}
	doc["outcome"], doc["op_version"], doc["reason"], doc["log_tail"] = "rolled_back", rec.From, rec.Reason, tail
	if c.JSON {
		return base.Result{Data: doc, Exit: base.CodeFailed}, nil
	}
	var msg strings.Builder
	fmt.Fprintf(&msg, "rolled_back %s to %s: %s", host, rec.From, rec.Reason)
	if len(tail) > 0 {
		msg.WriteString("\nthe new node's last log lines:")
		for _, l := range tail {
			msg.WriteString("\n  " + l)
		}
	}
	return base.Result{}, &base.Error{
		Message: msg.String(),
		Hint:    "the old node runs again on " + host + "; its sessions are exited (restart): run op resume <name>",
		Code:    base.CodeFailed,
	}
}
