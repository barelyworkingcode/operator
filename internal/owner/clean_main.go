package owner

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/install"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/release"
	"barelyworkingcode/operator/internal/telemetry"
)

// parseReleaseAddParams validates an owner.allow request for op release add: absolute files only,
// and command must name exactly those files by base name.
func parseReleaseAddParams(params json.RawMessage) (command string, files []string, ok bool) {
	var p struct {
		Command string   `json:"command"`
		Files   []string `json:"files"`
	}
	if json.Unmarshal(params, &p) != nil || len(p.Files) == 0 {
		return "", nil, false
	}
	bases := make([]string, len(p.Files))
	for i, f := range p.Files {
		if f == "" || !filepath.IsAbs(f) {
			return "", nil, false
		}
		bases[i] = filepath.Base(f)
	}
	if p.Command != "op release add "+strings.Join(bases, " ") {
		return "", nil, false
	}
	return p.Command, p.Files, true
}

// TryChiefCleanMain reports whether a local chief session's op release add may run with no ask
// and no standing grant: the builds sit in an intact release folder signed with the pinned key, every build
// is clean, all share one commit, that commit is an ancestor of refs/remotes/origin/main, and every darwin
// build carries a real, non-ad-hoc code signature. Any failure returns false so the caller falls through to
// BeginAsk; it never refuses and never writes the release-grant file.
func (m *Store) TryChiefCleanMain(ctx context.Context, caller protocol.Caller, params json.RawMessage, trace string) bool {
	if caller.Role != protocol.RoleChief || caller.Session == "" || caller.Remote() {
		return false
	}
	command, files, ok := parseReleaseAddParams(params)
	if !ok || !release.SumsSigned(files) {
		return false
	}
	var commit string
	for _, path := range files {
		c, ok := release.CommitOf(install.BuiltVersion(path))
		if !ok {
			return false
		}
		if commit == "" {
			commit = c
		} else if c != commit {
			return false
		}
	}
	if err := release.FetchOriginMain(ctx, m.stateDir); err != nil {
		return false
	}
	repo, err := release.FetchRepo(m.stateDir)
	if err != nil {
		return false
	}
	if repo == "" {
		repo, err = m.resolveReleaseGrantRepo("")
		if err != nil {
			return false
		}
	}
	fullCommit, err := release.CheckOnOriginMain(ctx, repo, commit)
	if err != nil {
		return false
	}
	for _, path := range files {
		if strings.HasPrefix(filepath.Base(path), "op-darwin-") && !release.SignedDarwin(path) {
			return false
		}
	}
	if m.logger != nil {
		_ = m.logger.Log(telemetry.Entry{
			Time: m.clock(), Level: "info",
			Msg: fmt.Sprintf("chief clean-main release add for %s (%s)", command, fullCommit),
			Op:  "authz.release", Status: "clean-main", Trace: trace, Session: caller.Session,
		})
	}
	return true
}
