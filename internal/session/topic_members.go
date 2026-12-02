package session

import (
	"context"
	"sort"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// Member is what a worker sees of a session in its own topic: nothing beyond these three fields.
type Member struct {
	Target string `json:"target"`
	Agent  string `json:"agent"`
	State  State  `json:"state"`
}

type MembersResult struct {
	Members []Member `json:"members"`
}

// topicMembers lists this node's PM and workers for the caller's own topic. The topic comes from the
// node's record of the calling session, never from the request, so a caller cannot name another topic.
func (m *Manager) topicMembers(_ context.Context, req serve.Request) (any, error) {
	if _, err := m.topicStore(); err != nil {
		return nil, err
	}
	id := m.ownTopic(req.Caller)
	if id == "" {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "no topic: you hold no topic on this node", Hint: "ask your operator: op ask \"…\""}
	}
	recs, err := m.List()
	if err != nil {
		return nil, failed(err)
	}
	members := []Member{}
	for _, rec := range recs {
		meta := rec.Meta()
		if meta.Topic != id && meta.LeadOf != id {
			continue
		}
		agent := ""
		if ar, ok := agentRecordOf(rec.Dir()); ok {
			agent = ar.Name
		}
		members = append(members, Member{Target: "local/" + meta.Name, Agent: agent, State: rec.Status().State})
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Target < members[j].Target })
	return MembersResult{Members: members}, nil
}

// ownTopic is the calling session's bound or led topic, "" for a caller that is not a session of this node, a claimed name included.
func (m *Manager) ownTopic(c protocol.Caller) string {
	if c.Session == "" || c.Carrier == protocol.CarrierTailnet || c.Node == protocol.NodeUnknown {
		return ""
	}
	rec, _, err := m.Lookup(c.Session)
	if err != nil {
		return ""
	}
	meta := rec.Meta()
	if meta.Topic != "" {
		return meta.Topic
	}
	return meta.LeadOf
}
