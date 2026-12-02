package session

import (
	_ "embed"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/telemetry"
)

//go:embed chief.md
var chiefSkill string

const rootOnlyMarker = "<!-- ---------- root-only:"

// chiefInstructions is ~/.op/chief.md when it is readable and not empty, else the built-in skill,
// followed by commands for finding tools and projects. When isLead is true, any root-only section
// is stripped so topic PMs do not inherit root-only commands.
func chiefInstructions(stateDir string, isLead bool, logger telemetry.Logger) string {
	text := chiefText(stateDir, logger)
	if isLead {
		if idx := strings.Index(text, rootOnlyMarker); idx >= 0 {
			text = strings.TrimRight(text[:idx], "\n")
		}
	}
	return text + "\n\n## Finding tools and projects\n" +
		"`op tool ls <host>` lists the tools and their configurations.\n" +
		"`op tool show <host> <tool>` shows one tool.\n" +
		"`op project ls` lists the projects.\n"
}

func chiefText(stateDir string, logger telemetry.Logger) string {
	b, err := os.ReadFile(filepath.Join(stateDir, "chief.md"))
	switch {
	case err == nil && strings.TrimSpace(string(b)) != "":
		return string(b)
	case err == nil:
		warnChief(logger, "chief.md is empty; using the built-in skill")
	case !os.IsNotExist(err):
		warnChief(logger, "cannot read chief.md; using the built-in skill: "+err.Error())
	}
	return chiefSkill
}

func warnChief(logger telemetry.Logger, msg string) {
	if logger != nil {
		_ = logger.Log(telemetry.Entry{Time: time.Now(), Level: "warn", Op: "session.start", Msg: msg})
	}
}

// chiefPath puts dir first in the PATH entry of env, once. A missing PATH becomes dir alone.
func chiefPath(env []string, dir string) []string {
	path := ""
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		v, ok := strings.CutPrefix(kv, "PATH=")
		if ok {
			path = v
		}
		return ok
	})
	rest := slices.DeleteFunc(filepath.SplitList(path), func(p string) bool { return p == dir || p == "" })
	return append(out, "PATH="+strings.Join(append([]string{dir}, rest...), string(os.PathListSeparator)))
}

// ownBinDir is the folder of this node's executable, symlinks resolved; empty when it is unknown.
func ownBinDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Dir(exe)
}
