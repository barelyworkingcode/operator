package protocol

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// FrameError is a line that could not be taken as a frame. The reader is
// still usable: the next call reads the next line.
type FrameError struct {
	ID string // "" when the line gave no readable id
	// Method and Trace are what a caller_forbidden line named, for the request log.
	Method, Trace string
	Err           *Error
}

func (e *FrameError) Error() string { return e.Err.Error() }
func (e *FrameError) Unwrap() error { return e.Err }

type Reader struct{ br *bufio.Reader }

func NewReader(r io.Reader) *Reader { return &Reader{br: bufio.NewReaderSize(r, 64<<10)} }

// Next returns the next frame, io.EOF at the end of input, a *FrameError for a
// bad line, or the read error.
func (r *Reader) Next() (Frame, error) {
	line, tooLong, err := r.readLine()
	if err != nil {
		return Frame{}, err
	}
	if tooLong {
		return Frame{}, &FrameError{Err: &Error{
			Code:    CodeFrameTooLarge,
			Message: fmt.Sprintf("a line is longer than %d bytes", MaxFrameBytes),
		}}
	}
	return parseFrame(line)
}

func (r *Reader) readLine() (line []byte, tooLong bool, err error) {
	for {
		chunk, rerr := r.br.ReadSlice('\n')
		if !tooLong {
			line = append(line, chunk...)
			tooLong = len(bytes.TrimRight(line, "\r\n")) > MaxFrameBytes
			if tooLong {
				line = nil
			}
		}
		switch {
		case rerr == nil:
			return bytes.TrimRight(line, "\r\n"), tooLong, nil
		case errors.Is(rerr, bufio.ErrBufferFull):
			continue
		case errors.Is(rerr, io.EOF) && (tooLong || len(line) > 0):
			return bytes.TrimRight(line, "\r\n"), tooLong, nil
		default:
			return nil, false, rerr
		}
	}
}

func parseFrame(line []byte) (Frame, error) {
	bad := func(id, format string, a ...any) error {
		return &FrameError{ID: id, Err: &Error{Code: CodeBadFrame, Message: fmt.Sprintf(format, a...)}}
	}
	var keys map[string]json.RawMessage
	if len(line) == 0 || line[0] != '{' || json.Unmarshal(line, &keys) != nil {
		return Frame{}, bad("", "the line is not a JSON object")
	}
	var id string
	_ = json.Unmarshal(keys["id"], &id)
	if _, ok := keys["caller"]; ok {
		var method, trace string
		_ = json.Unmarshal(keys["method"], &method)
		_ = json.Unmarshal(keys["trace"], &trace)
		return Frame{}, &FrameError{ID: id, Method: method, Trace: trace, Err: &Error{
			Code:    CodeCallerForbid,
			Message: "a frame may not carry a caller key: the carrier sets the caller",
		}}
	}
	var f Frame
	if err := json.Unmarshal(line, &f); err != nil {
		return Frame{}, bad(id, "%s", describe(err))
	}
	return f, nil
}

// describe names the bad field in plain words, without Go type names.
func describe(err error) string {
	var typeErr *json.UnmarshalTypeError
	var b64Err base64.CorruptInputError
	switch {
	case errors.As(err, &typeErr) && typeErr.Field != "":
		return fmt.Sprintf("the %q field has the wrong type", typeErr.Field)
	case errors.As(err, &b64Err):
		return "the data field is not valid base64"
	default:
		return "a field of the frame has a wrong value"
	}
}
