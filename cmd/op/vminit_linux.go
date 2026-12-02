package main

import "barelyworkingcode/operator/internal/vminit"

// vmInit runs op vm-init, PID 1 of a worker VM, before anything reads the state folder or opens a log:
// the kernel starts it as root with nothing mounted (init=/usr/local/bin/op -- vm-init).
func vmInit(args []string) (int, bool) {
	if len(args) == 0 || args[0] != "vm-init" {
		return 0, false
	}
	return vminit.Main(), true
}
