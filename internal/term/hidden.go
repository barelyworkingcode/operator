package term

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
)

// ErrInterrupted is returned by ReadHidden when SIGINT or SIGTERM ended the read.
var ErrInterrupted = errors.New("interrupted")

// ReadHidden prints the prompt on stderr and reads one line from the terminal f with echo off,
// at most limit bytes plus a few. The terminal is restored on return, and on SIGINT and
// SIGTERM before the call returns ErrInterrupted.
func ReadHidden(f *os.File, prompt string, limit int64) (string, error) {
	// Notify comes before echo goes off, so no signal finds the terminal quiet and unhandled.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)

	restore, err := EchoOff(f)
	if err != nil {
		return "", err
	}
	defer restore()

	fmt.Fprint(os.Stderr, prompt)
	type line struct {
		text string
		err  error
	}
	got := make(chan line, 1)
	go func() {
		text, err := bufio.NewReader(io.LimitReader(f, limit+4)).ReadString('\n')
		got <- line{text, err}
	}()
	select {
	case l := <-got:
		fmt.Fprintln(os.Stderr)
		if l.err != nil && l.err != io.EOF {
			return "", fmt.Errorf("cannot read the value: %v", l.err)
		}
		return l.text, nil
	case <-sig:
		restore()
		fmt.Fprintln(os.Stderr)
		return "", ErrInterrupted
	}
}
