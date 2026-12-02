//go:build !linux

package main

// vmInit: op vm-init exists only in the Linux op.
func vmInit([]string) (int, bool) { return 0, false }
