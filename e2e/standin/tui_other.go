//go:build !darwin && !linux && !windows

package main

import "errors"

// No terminal on this platform: the interactive mode refuses to start.
func stdinSize() (termSize, error) { return termSize{}, errors.New("no terminal") }

func stdinIsTerminal() bool { return false }

func onResize(func()) {}

func openInput() lineSource { return stdinLines() }

func watchResize(fn func()) { onResize(fn) }
