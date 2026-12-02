package session

import (
	"context"
	"fmt"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// StartNewHint is what an ended terminal session offers in place of a resume.
const StartNewHint = startNewHint

// keyGates serialises writes to one terminal, so two sends never interleave their keys. A gate stays held
// until its write has finished, even when the caller left first.
var keyGates = struct {
	mu sync.Mutex
	m  map[*Record]chan struct{}
}{m: map[*Record]chan struct{}{}}

// keyGate returns the gate of rec's terminal and drops it once the terminal ends, which a kill also brings
// about, so the map holds only live terminals.
func keyGate(rec *Record, tp Terminal) chan struct{} {
	keyGates.mu.Lock()
	defer keyGates.mu.Unlock()
	g, ok := keyGates.m[rec]
	if !ok {
		g = make(chan struct{}, 1)
		keyGates.m[rec] = g
		go func() {
			<-tp.Exited()
			keyGates.mu.Lock()
			delete(keyGates.m, rec)
			keyGates.mu.Unlock()
		}()
	}
	return g
}

// refuseTyping is the gate on a terminal session's keys: only operator class types. A worker is forbidden;
// a caller that proved nothing is told to log in, and nothing is typed.
func refuseTyping(name string, req serve.Request) *protocol.Error {
	switch req.Caller.Role {
	case protocol.RoleChief, protocol.RoleOperator:
		return nil
	case protocol.RoleWorker:
		return &protocol.Error{
			Code:    protocol.CodeForbidden,
			Message: fmt.Sprintf("a worker may not type into terminal session local/%s", name),
			Hint:    `to ask your operator: op ask "…"`,
		}
	}
	return &protocol.Error{
		Code:    protocol.CodeLoginNeeded,
		Message: "This needs the operator.",
		Hint:    "Ask them to run op owner login. Do not look for another way.",
	}
}

// typeKeys types text into a terminal session's tool and answers once the last byte is written. It writes no
// message file; the message event holds the id and the sender, never the text.
func (m *Manager) typeKeys(ctx context.Context, rec *Record, run Running, text string, req serve.Request) (SendResult, error) {
	name := rec.Name()
	if perr := refuseTyping(name, req); perr != nil {
		return SendResult{}, perr
	}
	if state, reason, gone := ended(rec); gone {
		return SendResult{}, notRunning(rec, state, reason)
	}
	tp, ok := run.(Terminal)
	if !ok {
		return SendResult{}, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("session local/%s has no running terminal", name), Hint: "run: op ps",
		}
	}
	a, err := adapterOf(rec)
	if err != nil {
		return SendResult{}, err
	}
	keys := a.Message(text)
	before := rec.Status().State

	gate := keyGate(rec, tp)
	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return SendResult{}, ctx.Err()
	case <-tp.Exited():
		return SendResult{}, m.terminalGone(rec)
	}
	// Nothing is written once the caller has gone. The Write itself cannot be interrupted: once it starts,
	// a cancel only stops the caller waiting for it.
	if ctx.Err() != nil {
		<-gate
		return SendResult{}, ctx.Err()
	}
	written := make(chan error, 1)
	go func() {
		_, err := tp.Pty().Write(keys)
		<-gate
		written <- err
	}()
	select {
	case err := <-written:
		if err != nil {
			select {
			case <-tp.Exited():
				return SendResult{}, m.terminalGone(rec)
			default:
			}
			return SendResult{}, &protocol.Error{
				Code: protocol.CodeFailed, Message: fmt.Sprintf("session local/%s did not take the keys: %v", name, err), Hint: "run: op ps",
			}
		}
	case <-ctx.Done():
		return SendResult{}, ctx.Err()
	}
	receivedAt := time.Now().UTC()

	id := rec.nextMessageID()
	from := req.Caller
	if err := rec.Update(Event{Kind: EventMessage, MessageID: id, From: &from, Trace: req.Trace}, func(s *Status) { s.Received++ }); err != nil {
		return SendResult{}, failed(err)
	}
	if err := rec.markConversationUsed(); err != nil {
		return SendResult{}, failed(err)
	}
	m.logSend(name, id, req.Trace)
	return SendResult{
		Name: name, MessageID: id, ReceivedAt: receivedAt,
		StateBefore: before, StateAfter: rec.Status().State, Unanswered: 0,
	}, nil
}

func (m *Manager) terminalGone(rec *Record) *protocol.Error {
	if rec.Trash() != "" {
		return notFound(rec.Name())
	}
	st := rec.Status()
	return notRunning(rec, st.State, st.Reason)
}

func (r *Record) nextMessageID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := fmt.Sprintf("m-%06d", r.nextMsg)
	r.nextMsg++
	return id
}
