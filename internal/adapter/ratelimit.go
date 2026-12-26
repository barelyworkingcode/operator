package adapter

import (
	"context"
	"errors"
	"time"
)

// ErrNoLimits says the tool has no rate-limit source on this node: not installed, or nothing written yet. Not a failure.
var ErrNoLimits = errors.New("no rate-limit source")

// FallbackError comes with a usable reading from a second-best source. The reader shows the reading, stale when it is
// older than the read interval, and logs Err when the first source failed or was missing; a nil Err means Source alone is the source.
type FallbackError struct {
	Source string // what answered: "the claude rate-limits file"
	Err    error  // why the first source did not; nil when Source alone is the source
}

func (e *FallbackError) Error() string {
	if e.Err == nil {
		return "read " + e.Source
	}
	return "fell back to " + e.Source + ": " + e.Err.Error()
}
func (e *FallbackError) Unwrap() error { return e.Err }

// LimitWindow is one quota window as a person reads it.
type LimitWindow struct {
	Name     string  // stable id within the provider: "five_hour"
	Label    string  // what a person reads: "5 hr"
	Used     float64 // percent
	ResetsAt int64   // unix seconds; 0 when the tool gives none
	Mins     int     // window length in minutes; 0 when unknown
	Pool     string  // quota pool within the provider: "Gemini Models"; empty when it has one
}

// Observed is what the node's sessions of one adapter reported (Record.RateLimit): the latest window of each name, in no
// order, and when the newest arrived.
type Observed struct {
	Windows []RateLimit
	At      time.Time
	Stale   bool `json:"-"` // At is older than one read interval
	Passive bool `json:"-"` // an event asked for this read: start no process
}

// RateLimitReader is an adapter whose tool can report its quota windows.
type RateLimitReader interface {
	LimitsLabel() string // the provider as a person reads it: "Claude"
	// ReadLimits reads the windows now. ErrNoLimits: no source on this node. *FallbackError: a usable second-best reading.
	ReadLimits(ctx context.Context, obs Observed) (wins []LimitWindow, takenAt int64, err error)
}

// OptionalRateLimitReader may be implemented by a RateLimitReader whose tool is omitted from usage snapshots when it has no reading.
type OptionalRateLimitReader interface {
	OmitWhenEmpty() bool
}
