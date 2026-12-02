package start

import (
	"context"
	"errors"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
)

// DialAs dials a node over the tailnet with the authority of a start's caller.
type DialAs func(ctx context.Context, host, trace string, a session.StartAuthority) (*client.Conn, error)

type nodeWorkerStarter struct {
	deps base.Deps
	dial DialAs
}

func NewWorkerStarter(deps base.Deps, dial DialAs) session.WorkerStarter {
	return nodeWorkerStarter{deps: deps, dial: dial}
}

func (s nodeWorkerStarter) StartWorker(ctx context.Context, req session.WorkerStartRequest) (session.StartResult, error) {
	p := req.Params
	plan := StartPlan{managedCheckout: req.ManagedCheckout, git: req.Git, delivered: req.Secrets, tailnetKey: req.TailnetKey, params: p, topic: req.Topic, topicNode: req.TopicNode, coordinated: req.TopicNode != "", effort: p.Effort, record: hosts.Tool{Adapter: p.Tool.Adapter}}
	plan.params.Effort = ""
	if s.dial != nil {
		plan.briefDial = func(ctx context.Context, host, trace string) (*client.Conn, error) {
			return s.dial(ctx, host, trace, req.Authority)
		}
	}
	started, err := startInContainer(ctx, s.deps, base.Call{Trace: req.Trace}, plan, req.Mode, req.Project, req.Project)
	if err != nil {
		var be *base.Error
		if errors.As(err, &be) {
			code := protocol.CodeFailed
			switch {
			case be.Wire == protocol.CodeWorkerLimit:
				code = be.Wire
			case be.Code == base.CodeNotFound:
				code = protocol.CodeNotFound
			}
			return session.StartResult{}, &protocol.Error{Code: code, Message: be.Message, Hint: be.Hint}
		}
		return session.StartResult{}, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error()}
	}
	return started.StartResult, nil
}
