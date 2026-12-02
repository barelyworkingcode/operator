package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// Writer is safe for concurrent use. After a failed write every later write fails.
type Writer struct {
	mu  sync.Mutex
	w   io.Writer
	err error
}

func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

func (w *Writer) Write(f Frame) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// HTML escaping would grow an echoed control object past what the caller sent.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(f); err != nil {
		return fmt.Errorf("encode frame %q: %w", f.ID, err)
	}
	b := buf.Bytes() // ends in the newline
	if len(b)-1 > MaxFrameBytes {
		return fmt.Errorf("frame %q is %d bytes, over the %d byte limit", f.ID, len(b)-1, MaxFrameBytes)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return w.err
	}
	// One Write call keeps a frame whole on the wire.
	if _, err := w.w.Write(b); err != nil {
		w.err = err
	}
	return w.err
}

// Err is the first write error, or nil.
func (w *Writer) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}
