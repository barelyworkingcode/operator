package service

import (
	"os"
	"os/exec"
)

func leadGroup(*exec.Cmd) {}

// killTree ends the process only: the standard library has no job objects, so a child may stay.
func killTree(cmd *exec.Cmd) { _ = cmd.Process.Kill() }

func endGroup(*exec.Cmd) {}

func signalOf(*exec.ExitError) string { return "" }

// buildEnv is an allowlist: nothing of the node's own environment passes but the four names below.
func buildEnv(j Job, in Entry, outType string) []string {
	j.OutType = outType
	env := []string{"USERPROFILE=" + j.workDir(), "TEMP=" + j.tmpDir(), "TMP=" + j.tmpDir()}
	for _, name := range []string{"PATH", "PATHEXT", "SystemRoot", "SystemDrive"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return append(env, opVars(j, in)...)
}
