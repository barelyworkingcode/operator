package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/outbox"
	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/schedule"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

// OutboxRetryEvery is how often the node looks for a node that answers again. OP_OUTBOX_RETRY
// overrides it, read once when the service is built, never below outboxRetryFloor.
const OutboxRetryEvery = 30 * time.Second

const (
	outboxRetryFloor = 50 * time.Millisecond
	outboxSendWithin = 15 * time.Second
	outboxMaxText    = protocol.MaxFrameBytes - 4096 // the send frame must fit one line
)

func outboxInterval() time.Duration {
	d, err := time.ParseDuration(os.Getenv("OP_OUTBOX_RETRY"))
	switch {
	case err != nil || d <= 0:
		return OutboxRetryEvery
	case d < outboxRetryFloor:
		return outboxRetryFloor
	}
	return d
}

type OutboxPutParams struct {
	Host string `json:"host"`
	Name string `json:"name"`
	Text string `json:"text"`
}

type OutboxPutResult struct {
	Queued   bool      `json:"queued"`
	ID       string    `json:"id,omitempty"`
	QueuedAt time.Time `json:"queued_at,omitzero"`
	Why      string    `json:"why,omitempty"` // when !Queued: "answers", "unknown", "role"
}

type hostState int

const (
	hostUnknown hostState = iota // no op-<host> device on the tailnet
	hostDown                     // a device is known, and none answers as <host>
	hostUp                       // one answers as <host>
)

type outcomeKind int

const (
	delivered outcomeKind = iota
	keep
	refused
)

type outcome struct {
	kind         outcomeKind
	code, reason string
}

// outboxPut keeps a worker's message for a node that does not answer. The CLI asks only after its own
// send failed; this node decides again, so a node that answers, or does not exist, is never queued for.
func (s *Service) outboxPut(ctx context.Context, req serve.Request) (any, error) {
	var p OutboxPutParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `outbox.put params are {"host", "name", "text"}`, Hint: "see docs/PROTOCOL.md"}
	}
	if req.Caller.Carrier == protocol.CarrierTailnet {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "outbox.put serves the callers of this machine, not the tailnet"}
	}
	if req.Caller.Role != protocol.RoleWorker {
		return OutboxPutResult{Why: "role"}, nil
	}
	if ValidName(p.Host) != nil || p.Host == "local" || !protocol.ValidSessionName(p.Name) || p.Text == "" || !outboxFits(p) {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "outbox.put needs a node name, a session name and text under 1 MiB", Hint: "see docs/PROTOCOL.md"}
	}
	s.mu.Lock()
	tn := s.tailnet
	s.mu.Unlock()
	if tn == nil {
		return OutboxPutResult{Why: "unknown"}, nil
	}
	state, _ := s.probe(ctx, tn, p.Host)
	switch state {
	case hostUp:
		return OutboxPutResult{Why: "answers"}, nil
	case hostUnknown:
		return OutboxPutResult{Why: "unknown"}, nil
	}
	s.logExpired(s.outbox.Sweep())
	e, err := s.outbox.Put(outbox.Entry{
		Host: p.Host, Name: p.Name, Text: p.Text, Trace: req.Trace,
		From: outbox.Sender{Role: req.Caller.Role, Session: req.Caller.Session},
	})
	if err != nil {
		var full *outbox.FullError
		if errors.As(err, &full) {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: full.Error(), Hint: "the node sends them when the target answers; see ~/.op/outbox/pending"}
		}
		s.outboxLog("error", "outbox.put", req.Trace, req.Caller.Session, err.Error())
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("keep the message in the outbox: %v", err)}
	}
	s.outboxLog("info", "outbox.queued", req.Trace, e.From.Session, "")
	s.wakeOutbox()
	return OutboxPutResult{Queued: true, ID: e.ID, QueuedAt: e.QueuedAt}, nil
}

// outboxFits says whether the send frame for p fits one line once JSON-encoded, where escapes
// can make the text longer than its byte count.
func outboxFits(p OutboxPutParams) bool {
	if len(p.Text) > outboxMaxText {
		return false
	}
	b, err := json.Marshal(map[string]string{"name": p.Name, "text": p.Text})
	return err == nil && len(b) <= outboxMaxText
}

// probe says whether an op-<host> device answers a hello under the name <host>.
func (s *Service) probe(ctx context.Context, tn peernet.Network, host string) (hostState, peernet.Peer) {
	list, err := tn.Peers(ctx)
	if err != nil {
		return hostUnknown, peernet.Peer{}
	}
	var cands []peernet.Peer
	for _, p := range list {
		if p.Device == DevicePrefix+host {
			cands = append(cands, p)
		}
	}
	if len(cands) == 0 {
		return hostUnknown, peernet.Peer{}
	}
	for _, p := range cands {
		if !p.Addr.IsValid() || (p.Online != nil && !*p.Online) {
			continue
		}
		if name, err := peerName(ctx, tn, p); err == nil && name == host {
			return hostUp, p
		}
	}
	return hostDown, cands[0]
}

// OutboxJob is the retry of kept messages: a round every interval, and on a wake from outbox.put or a join.
// It does nothing until the tailnet is joined.
func (s *Service) OutboxJob() schedule.Job {
	return schedule.Job{Name: "outbox", Every: outboxInterval(), Run: func(ctx context.Context) error {
		// The round joins the service's group and ends with its context, so Close and Suspend wait for it
		// and a handover never has two nodes draining together.
		s.mu.Lock()
		tn, svcCtx := s.tailnet, s.ctx
		if tn == nil || svcCtx.Err() != nil {
			s.mu.Unlock()
			return nil
		}
		s.wg.Add(1)
		s.mu.Unlock()
		defer s.wg.Done()
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(svcCtx, cancel)()
		s.drainOutbox(ctx, tn)
		return nil
	}}
}

// drainOutbox is one round: expire, then one goroutine per host, each in message order. A host that
// does not answer holds back its own mail only.
func (s *Service) drainOutbox(ctx context.Context, tn peernet.Network) {
	s.logExpired(s.outbox.Sweep())
	hosts, err := s.outbox.Hosts()
	if err != nil {
		s.outboxLog("error", "outbox.drain", "", "", err.Error())
		return
	}
	var wg sync.WaitGroup
	for _, h := range hosts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.drainHost(ctx, tn, h)
		}()
	}
	wg.Wait()
}

func (s *Service) drainHost(ctx context.Context, tn peernet.Network, host string) {
	entries, err := s.outbox.Pending(host)
	if err != nil {
		s.outboxLog("error", "outbox.drain", "", "", err.Error())
		return
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		out := s.deliverQueued(ctx, tn, e)
		switch out.kind {
		case keep:
			return
		case delivered:
			if err := s.outbox.Done(e.ID); err != nil {
				s.outboxLog("error", "outbox.delivered", e.Trace, e.From.Session, "remove "+e.ID+": "+err.Error())
				return
			}
			s.outboxLog("info", "outbox.delivered", e.Trace, e.From.Session, "")
		case refused:
			if err := s.outbox.Refuse(e.ID, out.code, out.reason); err != nil {
				s.outboxLog("error", "outbox.refused", e.Trace, e.From.Session, "move "+e.ID+": "+err.Error())
				return
			}
			s.outboxLog("warn", "outbox.refused", e.Trace, e.From.Session, out.code+": "+out.reason)
		}
	}
}

// deliverQueued sends one stored message as the worker that queued it. The assertion is signed now,
// for 60 s; the file holds none. Only an answer from the peer ends a message: no answer keeps it.
func (s *Service) deliverQueued(ctx context.Context, tn peernet.Network, e outbox.Entry) outcome {
	state, peer := s.probe(ctx, tn, e.Host)
	if state != hostUp {
		return outcome{kind: keep}
	}
	c := protocol.Caller{Role: e.From.Role, Session: e.From.Session}
	if c.Role != protocol.RoleWorker {
		return outcome{kind: refused, code: "role", reason: "only a worker's message is kept"}
	}
	conn, err := s.connectCaller(ctx, tn, peer, c)
	if err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) {
			return outcome{kind: refused, code: perr.Code, reason: perr.Message}
		}
		return outcome{kind: keep}
	}
	defer conn.Close()
	cctx, cancel := context.WithTimeout(ctx, outboxSendWithin)
	defer cancel()
	var res json.RawMessage
	err = conn.CallTrace(cctx, e.Trace, "send", map[string]string{"name": e.Name, "text": e.Text}, &res)
	var perr *protocol.Error
	switch {
	case err == nil:
		return outcome{kind: delivered}
	case errors.As(err, &perr):
		return outcome{kind: refused, code: perr.Code, reason: perr.Message}
	}
	return outcome{kind: keep}
}

// connectCaller dials the peer and says hello as c. The hello carries no credential, as forward strips it.
func (s *Service) connectCaller(ctx context.Context, tn peernet.Network, p peernet.Peer, c protocol.Caller) (*client.Conn, error) {
	s.mu.Lock()
	self := s.cfg.Name
	s.mu.Unlock()
	hctx, cancel := context.WithTimeout(ctx, peerTimeout)
	defer cancel()
	hello := protocol.Hello{Session: c.Session, Role: c.Role, Node: self}
	if s.onContainer() {
		hello.Role = protocol.RoleWorker
	}
	return client.ConnectHello(hctx, tailnetDialer{tn: tn, addr: p.Addr}, "", hello)
}

func (s *Service) logUnreadable(id string, cause error) {
	s.outboxLog("warn", "outbox.unreadable", "", "", "moved "+id+" to refused: "+cause.Error())
}

func (s *Service) logExpired(dropped []outbox.Entry, err error) {
	if err != nil {
		s.outboxLog("error", "outbox.expired", "", "", err.Error())
	}
	for _, e := range dropped {
		s.outboxLog("warn", "outbox.expired", e.Trace, e.From.Session, "dropped "+e.ID+" for "+e.Host+"/"+e.Name+": older than 7 days")
	}
}

// outboxLog writes a line about a session's queued message. It never holds the message text.
func (s *Service) outboxLog(level, op, trace, session, detail string) {
	e := telemetry.Entry{Time: time.Now(), Level: level, Msg: op, Op: op, Status: "ok", Trace: trace, Session: session}
	if level == "error" {
		e.Status = "error"
	}
	e.Error = strings.TrimSpace(detail)
	_ = s.logger.Log(e)
}
