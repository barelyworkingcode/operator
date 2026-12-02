package session

import (
	"strconv"
	"strings"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/telemetry"
)

// launchBriefOf is the session's launch line for op ps --launch: the harness command the adapter
// would build, with the appended prompt replaced by its size, and the head of the prompt. It
// discards the environment, so no secret env, token FD or credential is ever read.
func launchBriefOf(rec *Record, logger telemetry.Logger) *LaunchBrief {
	meta := rec.Meta()
	a, ok := adapter.Lookup(meta.Adapter)
	if !ok {
		return nil
	}
	instructions := instructionsOf(rec, logger)
	launch := adapter.Launch{Path: meta.Path, Dir: meta.Dir, SessionID: meta.SessionID, Instructions: instructions, Args: meta.Args, Model: meta.Model}
	argv, _ := a.Command(launch)
	if instructions != "" {
		size := "<" + strconv.Itoa(len(instructions)) + " bytes>"
		for i, arg := range argv {
			if strings.Contains(arg, instructions) {
				argv[i] = size
			}
		}
	}
	redactArgv(argv)
	brief := &LaunchBrief{Argv: argv, PromptBytes: len(instructions)}
	if instructions != "" {
		brief.PromptHead = promptHead(instructions)
	}
	return brief
}

// promptHead is the head of the appended prompt: its first 5 lines, each cut at 200 characters,
// redacted.
func promptHead(s string) string {
	lines := strings.Split(s, "\n")
	if len(lines) > 5 {
		lines = lines[:5]
	}
	for i, l := range lines {
		if r := []rune(l); len(r) > 200 {
			lines[i] = string(r[:200])
		}
	}
	return redactLaunch(strings.Join(lines, "\n"))
}
