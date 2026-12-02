package main

import (
	"fmt"
	"os"
	"os/exec"
	"time"
)

const (
	spawnEnv = "STANDIN_SPAWN_PATH"
	// sleeperEnv marks a copy started by `standin child`.
	sleeperEnv = "STANDIN_SLEEPER"
)

var (
	// held keeps the spawned child's FIFO open for as long as the child runs.
	held *os.File
	// lingerHold keeps the lingering harness's FIFO open; lingering keeps the
	// harness alive after its stdin closes.
	lingerHold *os.File
	lingering  bool
)

// spawn starts a child in this process group. It has no stdout, so it never
// holds the pipe the node reads.
func spawn(path string) {
	self, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), spawnEnv+"="+path)
	if err := cmd.Start(); err == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// childReply starts the sleeping copy and answers "child: pid=<n>". The copy
// has no stdout, so it never holds the pipe the node reads.
func childReply() string {
	self, err := os.Executable()
	if err != nil {
		return "child: error=" + err.Error()
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), sleeperEnv+"=1")
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return "child: error=" + err.Error()
	}
	go func() { _ = cmd.Wait() }()
	return fmt.Sprintf("child: pid=%d", cmd.Process.Pid)
}

// runChild opens the path for writing, which waits for a reader, and then
// blocks until it is killed. The reader sees EOF only when the child is gone.
func runChild(path string) {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		os.Exit(1)
	}
	held = f
	// Sleep, not select{}: a runtime with every goroutine asleep aborts.
	for {
		time.Sleep(time.Hour)
	}
}

// linger opens the path for writing, which waits for a reader, and holds it.
// The harness then outlives the close of its stdin, as a harness does that a
// crashed node leaves behind; only a signal ends it.
func linger(path string) {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return
	}
	lingerHold, lingering = f, true
}
