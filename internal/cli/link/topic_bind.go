package link

import (
	"context"
	"errors"
	"fmt"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/topic"
)

// JoinAndBind lists a worker started on another node in a topic on this node, then binds it on that node.
// With no topicID the worker joins a topic of its own, titled by its target. It returns the topic's id.
// The binding comes before any first message, because the serving node guards a bound worker as open.
// With bind false the worker is only listed: its start was not over the tailnet, so the node cannot bind it.
func JoinAndBind(deps base.Deps, trace, host, topicID, name, target, harness string, brief, bind bool, wait time.Duration) (string, error) {
	join := &topic.Participant{Session: target, Harness: harness}
	var out topic.Record
	if topicID != "" {
		err := CallNode(deps, hosts.Local, trace, "topic.join", session.TopicParams{ID: topicID, Join: join}, &out)
		if err != nil {
			var be *base.Error
			if errors.As(err, &be) {
				if brief {
					be.Message = fmt.Sprintf("%s started, but it did not join topic %s, so its first message was not sent: %s", target, topicID, be.Message)
				} else {
					be.Message = fmt.Sprintf("%s started, but it did not join topic %s: %s", target, topicID, be.Message)
				}
			}
			return "", err
		}
	} else {
		_ = CallNode(deps, hosts.Local, trace, "topic.new", session.TopicParams{Title: target, Join: join}, &out)
	}
	if out.ID == "" || !bind {
		return out.ID, nil
	}
	ctx := context.Background()
	deadline := time.Now().Add(wait)
	conn, err := ConnectHost(ctx, deps, host, trace)
	for err != nil && peerNotReady(err) && time.Now().Before(deadline) {
		time.Sleep(min(peerRetryPause, time.Until(deadline)))
		if !time.Now().Before(deadline) {
			break
		}
		conn, err = ConnectHost(ctx, deps, host, trace)
	}
	if err == nil {
		defer conn.Close()
		var bound session.TopicBindResult
		params := session.TopicBindParams{ID: out.ID, Name: name}
		if cerr := conn.Call(ctx, "topic.bind", params, &bound); cerr != nil {
			err = NodeCallError(host, fmt.Errorf("topic.bind: %w", cerr))
		}
	}
	if err != nil {
		var be *base.Error
		if errors.As(err, &be) {
			be.Message = fmt.Sprintf("%s started, but it is not bound to topic %s and got no first message: %s", target, out.ID, be.Message)
		}
		return "", err
	}
	return out.ID, nil
}

func peerNotReady(err error) bool {
	if silentPeer(err) {
		return true
	}
	var be *base.Error
	return errors.As(err, &be) && be.Code == base.CodeNotFound
}
