package base

import (
	"fmt"
	"io"
)

type Error struct {
	Message string `json:"error"`
	Hint    string `json:"hint"`
	Code    int    `json:"exit_code"`
	Wire    string `json:"-"`
	// Node names the node that can answer; set with a topic_elsewhere answer, never printed.
	Node string `json:"-"`
	// Silent is set when the node gave no reply at all; a node that answers with an error is not silent. Never printed.
	Silent bool `json:"-"`
	// SkipLoginOffer preserves a login refusal whose remedy cannot be handled by local login.
	SkipLoginOffer bool `json:"-"`
}

func (e *Error) Error() string { return e.Message }

func Failed(hint, format string, a ...any) *Error {
	return &Error{Message: fmt.Sprintf(format, a...), Hint: hint, Code: CodeFailed}
}

func Usage(hint, format string, a ...any) *Error {
	return &Error{Message: fmt.Sprintf(format, a...), Hint: hint, Code: CodeUsage}
}

func (e *Error) WriteText(w io.Writer) {
	fmt.Fprintf(w, "op: %s\nhint: %s\n", e.Message, e.Hint)
}
