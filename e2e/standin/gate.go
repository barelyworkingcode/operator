package main

import (
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"time"
)

// gateBeat is how often `standin gate` writes a line while it waits.
const gateBeat = 200 * time.Millisecond

// interruptFileEnv names a file that gets the raw interrupt request of each cancel, one line per
// request, written before the stand-in answers it, so a test knows the tool saw the request.
const interruptFileEnv = "STANDIN_INTERRUPT_FILE"

var (
	// interruptCh carries an accepted interrupt to the turn that waits.
	interruptCh = make(chan struct{}, 1)
	// ignoreInterrupt is set by `standin ignore-interrupt` in a message: the stand-in answers the
	// request with its response line and does nothing else, as a tool that cannot end its turn.
	ignoreInterrupt atomic.Bool
	// turnRunning is true from the moment a message is queued until its turn ends.
	turnRunning atomic.Bool
)

func recordInterrupt(raw []byte) {
	path := os.Getenv(interruptFileEnv)
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	line := string(raw)
	for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
		line = line[:len(line)-1]
	}
	_, _ = f.WriteString(line + "\n")
}

// interrupt is what a mode does with an interrupt request: record it, answer it, and, unless the
// stand-in ignores interrupts or no turn runs, end the turn that waits.
func interrupt(raw []byte, respond func()) {
	recordInterrupt(raw)
	respond()
	if ignoreInterrupt.Load() || !turnRunning.Load() {
		return
	}
	select {
	case interruptCh <- struct{}{}:
	default:
	}
}

func drainInterrupt() {
	select {
	case <-interruptCh:
	default:
	}
}

// noteIgnore reads `standin ignore-interrupt` out of a message as the reader takes it.
func noteIgnore(text string) {
	for _, c := range commands(text) {
		if c.name == "ignore-interrupt" {
			ignoreInterrupt.Store(true)
		}
	}
}

// waitFifo waits for the end of the file at path, or for an interrupt. It reports the interrupt.
func waitFifo(path string) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if f, err := os.Open(path); err == nil {
			_, _ = io.Copy(io.Discard, f)
			f.Close()
		}
	}()
	select {
	case <-done:
		return false
	case <-interruptCh:
		return true
	}
}

// gate writes a line every gateBeat until the file at path ends, and reports an interrupt.
func gate(path string) bool {
	open := make(chan struct{})
	go func() {
		defer close(open)
		f, err := os.Open(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "standin gate:", err)
			os.Exit(2)
		}
		_, _ = io.Copy(io.Discard, f)
		f.Close()
	}()
	tick := time.NewTicker(gateBeat)
	defer tick.Stop()
	for {
		select {
		case <-open:
			return false
		case <-interruptCh:
			return true
		case <-tick.C:
			assistant(map[string]any{"type": "text", "text": "gate"})
		}
	}
}
