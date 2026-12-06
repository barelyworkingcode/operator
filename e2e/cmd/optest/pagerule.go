package main

import (
	"os/exec"
	"strings"
)

// pagePaths are the paths whose change requires the page tests (docs/testing.md §2).
var pagePaths = []string{
	"internal/page", "internal/cli/page", "internal/cli/mockup",
	"e2e/page", "e2e/fx", "e2e/standin", "e2e/cmd/optest", "e2e/cmd/fixture", "e2e/image", "e2e/wire",
	"go.mod", "go.sum", "cmd/op", "scripts",
	"internal/protocol", "internal/session", "internal/node", "internal/topic", "internal/mesh", "internal/client",
	"internal/state", "internal/serve", "internal/transport", "internal/authz", "internal/owner", "internal/fleet",
	"internal/project", "internal/usage", "internal/tools", "internal/mcp", "internal/peernet", "internal/peerworkers",
	"internal/workers", "internal/release",
}

func pageRule(changed []string) bool {
	if len(changed) == 0 {
		return true
	}
	for _, c := range changed {
		for _, p := range pagePaths {
			if c == p || strings.HasPrefix(c, p+"/") {
				return true
			}
		}
	}
	return false
}

func appsOnly(changed []string) bool {
	if len(changed) == 0 {
		return false
	}
	for _, c := range changed {
		if !strings.HasPrefix(c, "apps/") {
			return false
		}
	}
	return true
}

func changedFiles() ([]string, error) {
	out, err := exec.Command("git", "merge-base", "HEAD", "origin/main").Output()
	if err != nil {
		return nil, err
	}
	base := strings.TrimSpace(string(out))
	var files []string
	for _, args := range [][]string{{"diff", "--no-renames", "--name-only", "-z", base}, {"ls-files", "-z", "--others", "--exclude-standard"}} {
		out, err := exec.Command("git", args...).Output()
		if err != nil {
			return nil, err
		}
		files = append(files, strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 })...)
	}
	return files, nil
}
