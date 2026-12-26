package main

import (
	"slices"
	"testing"
	"time"
)

func TestRunningTests(t *testing.T) {
	r := newRunning()
	for _, l := range []string{
		"=== RUN   TestDone", "=== RUN   TestHung", "=== RUN   TestHung/sub", "=== RUN   TestWait", "=== PAUSE TestWait",
		"=== RUN   TestPar", "=== PAUSE TestPar", "=== CONT  TestPar", "    --- PASS: TestHung/sub (0.00s)", "--- PASS: TestDone (0.01s)",
	} {
		r.line(l)
	}
	if got := r.names(); !slices.Equal(got, []string{"TestHung", "TestPar"}) {
		t.Fatalf("running: got %v", got)
	}
	r.since["TestPar"] = time.Now()
	if got := r.over(time.Now().Add(time.Minute), testLimit); got != "" {
		t.Fatalf("over at 1m: got %q", got)
	}
	r.since["TestHung"] = time.Now().Add(-testLimit)
	if got := r.over(time.Now().Add(time.Second), testLimit); got != "TestHung" {
		t.Fatalf("over at 2m1s: got %q, want TestHung", got)
	}
}
