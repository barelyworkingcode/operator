// Package notify tells the owner, through one notifier, when a session needs them, stalls or dies.
package notify

import (
	"context"
	"fmt"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/secret"
)

const (
	KindPushover = "pushover"
	KindLog      = "log"

	StateTest    = "test"
	StateMessage = "message"
	StateDown    = "down"

	ClassQuestion  = "question"
	ClassEpic      = "epic"
	ClassBroken    = "broken"
	ClassAttention = "attention"
	ClassMessage   = "message"
	// ClassTest is the class of a test notification: no filter holds it.
	ClassTest = "test"
)

// Classes are the names a classes list in notify.json may hold.
var Classes = []string{ClassQuestion, ClassEpic, ClassBroken, ClassAttention, ClassMessage}

// ValidClass reports whether c is a name a classes list may hold.
func ValidClass(c string) bool { return slices.Contains(Classes, c) }

type Notification struct {
	Time    time.Time `json:"time"`
	Node    string    `json:"node"`
	Session string    `json:"session,omitempty"`
	State   string    `json:"state"`
	Reason  string    `json:"reason,omitempty"`
	Seq     int       `json:"seq,omitempty"`
	Class   string    `json:"class,omitempty"`
	Text    string    `json:"text"`
}

type Notifier interface {
	Kind() string
	// Send's error never holds a secret value.
	Send(ctx context.Context, n Notification) error
}

// BuildError is a notifier that cannot be built, with the next step.
type BuildError struct{ Message, Hint string }

func (e *BuildError) Error() string { return e.Message }

// New builds the notifier cfg names, wrapped to push to each registered iPhone when apns_key_id is set. Its error is a *BuildError.
func New(cfg Config, store secret.Store, pageBase func() string, pushes func() ([]owner.AppPush, error), prune func(owner.AppPush, string)) (Notifier, error) {
	base, err := newBase(cfg, store, pageBase)
	if err != nil || cfg.ApnsKeyID == "" {
		return base, err
	}
	return withAPNs(base, cfg, store, pushes, prune)
}

func newBase(cfg Config, store secret.Store, pageBase func() string) (Notifier, error) {
	switch cfg.Kind {
	case KindLog:
		return logNotifier{}, nil
	case KindPushover:
		return newPushover(cfg, store, pageBase)
	}
	return nil, &BuildError{
		Message: fmt.Sprintf("notify kind %q is not pushover or log", cfg.Kind),
		Hint:    "fix ~/.op/notify.json",
	}
}

// logNotifier sends nothing: the journal is its only output.
type logNotifier struct{}

func (logNotifier) Kind() string                             { return KindLog }
func (logNotifier) Send(context.Context, Notification) error { return nil }
