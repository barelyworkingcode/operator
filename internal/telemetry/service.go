package telemetry

import (
	"time"

	"barelyworkingcode/operator/internal/protocol"
)

// LogOp logs one operation at the given level; a non-nil err marks it failed.
func LogOp(l Logger, level, op string, err error) {
	e := Entry{Time: time.Now(), Level: level, Msg: op, Op: op, Status: "ok", Trace: NewTrace()}
	if err != nil {
		e.Status, e.Error = "error", err.Error()
	}
	_ = l.Log(e)
}

// ConfigError turns the result of loading a service's config file into the *protocol.Error a
// handler returns: a bad file, or a missing one (ok false) that means the node is not that service.
func ConfigError(err error, ok bool, missingMsg, fixHint, startHint string) error {
	switch {
	case err != nil:
		return &protocol.Error{Code: protocol.CodeBadParams, Message: err.Error(), Hint: fixHint}
	case !ok:
		return &protocol.Error{Code: protocol.CodeFailed, Message: missingMsg, Hint: startHint}
	}
	return nil
}
