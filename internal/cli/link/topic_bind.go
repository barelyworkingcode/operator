package link

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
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
func JoinAndBind(deps base.Deps, trace, host, topicID, name, target, harness, agent string, brief, bind bool, wait time.Duration) (string, error) {
	join := &topic.Participant{Session: target, Harness: harness, Agent: agent}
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

var topicTail = regexp.MustCompile(`^[0-9a-f]{6}$`)

// TopicID gives the full id for a full id, "P#N", or the last 6 hex of a random id (matched against topic.ls,
// exactly one match). Anything else is a usage error.
func TopicID(deps base.Deps, trace, arg string) (string, error) {
	if topic.ValidID(arg) {
		return arg, nil
	}
	if id, ok := topic.ParseRef(arg); ok {
		return id, nil
	}
	if !topicTail.MatchString(arg) {
		return "", base.Usage("a topic id looks like <project>-<n>, <project>#<n> or the last 6 hex of a random id; see: op topic ls", "%q is not a topic id", arg)
	}
	var res session.TopicsResult
	if err := CallNode(deps, hosts.Local, trace, "topic.ls", struct{}{}, &res); err != nil {
		return "", err
	}
	var found []string
	for _, r := range res.Topics {
		if topic.Short(r.ID) == r.ID && strings.HasSuffix(r.ID, arg) {
			found = append(found, r.ID)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return "", &base.Error{Message: "no such topic: " + arg, Hint: "run: op topic ls", Code: base.CodeNotFound}
	}
	return "", base.Usage("pass the full id; see: op topic ls", "%d topics end in %s", len(found), arg)
}
