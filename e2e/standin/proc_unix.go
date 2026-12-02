//go:build !windows

package main

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

func processGroup() int { return syscall.Getpgrp() }

// ignoreTerm keeps the harness alive past SIGTERM. Each SIGTERM writes
// "term\n" to path, which tells a test that the node has begun to stop it.
func ignoreTerm(path string) {
	ch := make(chan os.Signal, 4)
	signal.Notify(ch, syscall.SIGTERM)
	go func() {
		for range ch {
			if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
				_, _ = f.WriteString("term\n")
				f.Close()
			}
		}
	}()
}

func onTerm(fn func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM)
	go func() {
		<-ch
		fn()
	}()
}

func detach(*exec.Cmd) {}
