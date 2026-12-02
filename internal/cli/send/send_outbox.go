package send

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"errors"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/session"
)

// queuedNote is what the sender's node kept for a node that does not answer.
type queuedNote struct {
	ID       string    `json:"id"`
	Host     string    `json:"host"`
	Name     string    `json:"name"`
	QueuedAt time.Time `json:"queued_at"`
}

// outboxFull is the text the node's outbox.put gives past a cap; it is the one put failure the sender reads.
const outboxFull = "the outbox on this node is full"

// sendOrQueue sends once. A failure that a missing node can show (exit 1 or 3), to a remote host,
// with no image, asks the sender's own node to queue the text. The node decides: when it answers
// queued:false, or cannot be asked, the original error comes back. A nil note means res holds the answer.
func sendOrQueue(deps base.Deps, t link.SessionTarget, trace string, params session.SendParams, res *session.SendResult) (*queuedNote, error) {
	err := link.CallNode(deps, t.Host, trace, "send", params, res)
	if err == nil {
		return nil, nil
	}
	var e *base.Error
	if !errors.As(err, &e) || (e.Code != base.CodeFailed && e.Code != base.CodeNotFound) {
		return nil, err
	}
	if t.Host == hosts.Local || len(params.Images) > 0 {
		return nil, err
	}
	var put mesh.OutboxPutResult
	perr := link.CallNode(deps, hosts.Local, trace, "outbox.put", mesh.OutboxPutParams{Host: t.Host, Name: t.Name, Text: params.Text}, &put)
	if perr != nil {
		var pe *base.Error
		if errors.As(perr, &pe) && strings.Contains(pe.Message, outboxFull) {
			return nil, perr
		}
		return nil, err
	}
	if !put.Queued {
		return nil, err
	}
	return &queuedNote{ID: put.ID, Host: t.Host, Name: t.Name, QueuedAt: put.QueuedAt}, nil
}
