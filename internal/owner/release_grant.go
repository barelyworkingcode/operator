package owner

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/install"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/release"
	"barelyworkingcode/operator/internal/telemetry"
)

const (
	ReleaseGrantTTL         = 12 * time.Hour
	ReleaseGrantMaxReleases = 6
	AskRevoke               = "revoke"

	releaseGrantFile = "release-grant.json"
)

// ReleaseGrant is a standing grant for op release add, signed by the passkey or approved on a direct-admitted device.
type ReleaseGrant struct {
	ID          string    `json:"id"`           // "rg-" + 8 random hex
	IssuedAt    string    `json:"issued_at"`    // RFC3339 UTC
	ExpiresAt   string    `json:"expires_at"`   // RFC3339 UTC; IssuedAt + ttl (0 < ttl <= 12h)
	MaxReleases int       `json:"max_releases"` // always 6
	Used        int       `json:"used"`         // 0..6
	Repo        string    `json:"repo"`         // cleaned abs path, frozen at signing
	Nonce       string    `json:"nonce"`        // 16 random bytes, base64url
	RPID        string    `json:"rp_id"`
	Origin      string    `json:"origin"`
	Assertion   Assertion `json:"assertion"`             // ES256 assertion over ReleaseGrantChallenge
	ApprovedBy  string    `json:"approved_by,omitempty"` // "human:<label>": a direct-admitted device approved it, and it has no assertion
}

// ReleaseGrantStatus is the read-only summary returned by asks and login.wait.
type ReleaseGrantStatus struct {
	Active      bool   `json:"active"`
	ID          string `json:"id,omitempty"`
	IssuedAt    string `json:"issued_at,omitempty"`
	ExpiresAt   string `json:"expires_at,omitempty"`
	MaxReleases int    `json:"max_releases,omitempty"`
	Used        int    `json:"used,omitempty"`
	Remaining   int    `json:"remaining,omitempty"`
	Repo        string `json:"repo,omitempty"`
}

// ReleaseGrantUse is passed to the release-grant hook on each auto-approved release.
type ReleaseGrantUse struct {
	GrantID     string
	Used        int
	MaxReleases int
	Commit      string // full 40-hex commit
	Command     string
}

// ReleaseGrantChallenge is the deterministic WebAuthn challenge the owner's passkey signs.
func ReleaseGrantChallenge(nodeID string, g ReleaseGrant) string {
	sum := sha256.Sum256([]byte("op-release-grant-v1\n" + nodeID + "\n" + g.ID + "\n" + g.IssuedAt + "\n" + g.ExpiresAt + "\n" + strconv.Itoa(g.MaxReleases) + "\n" + g.Repo + "\n" + g.Nonce))
	return b64enc(sum[:])
}

func (g ReleaseGrant) status() *ReleaseGrantStatus {
	return &ReleaseGrantStatus{
		Active:      true,
		ID:          g.ID,
		IssuedAt:    g.IssuedAt,
		ExpiresAt:   g.ExpiresAt,
		MaxReleases: g.MaxReleases,
		Used:        g.Used,
		Remaining:   g.MaxReleases - g.Used,
		Repo:        g.Repo,
	}
}

// SetReleaseGrantHook sets what runs synchronously when a standing release grant auto-approves op release add.
// A non-nil error falls back to the normal owner Allow without consuming a grant slot.
func (m *Store) SetReleaseGrantHook(f func(ReleaseGrantUse) error) {
	m.mu.Lock()
	m.releaseGrantHook = f
	m.mu.Unlock()
}

func (m *Store) releaseGrantPath() string {
	return filepath.Join(m.stateDir, "authz", releaseGrantFile)
}

func expandHome(path, home string) string {
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(home, filepath.FromSlash(path[2:]))
	}
	return path
}

func ownerWorkDir(stateDir string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot find home folder")
	}
	b, err := os.ReadFile(filepath.Join(stateDir, "workers.json"))
	if errors.Is(err, os.ErrNotExist) {
		return filepath.Join(home, "op"), nil
	}
	if err != nil {
		return "", err
	}
	var w struct {
		WorkDir string `json:"workdir"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return "", err
	}
	if w.WorkDir == "" {
		return filepath.Join(home, "op"), nil
	}
	return filepath.Clean(expandHome(w.WorkDir, home)), nil
}

func (m *Store) resolveReleaseGrantRepo(repo string) (string, error) {
	if repo == "" {
		b, err := os.ReadFile(filepath.Join(m.stateDir, "projects.json"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", &protocol.Error{Code: protocol.CodeBadParams, Message: "cannot load projects.json: " + err.Error(), Hint: "pass --repo <dir>"}
		}
		if err == nil {
			var doc struct {
				Projects []struct {
					Name string `json:"name"`
					Dir  string `json:"dir"`
				} `json:"projects"`
			}
			if jerr := json.Unmarshal(b, &doc); jerr != nil {
				return "", &protocol.Error{Code: protocol.CodeBadParams, Message: "cannot decode projects.json: " + jerr.Error(), Hint: "pass --repo <dir>"}
			}
			foundOperator := false
			for _, p := range doc.Projects {
				if p.Name == "operator" {
					foundOperator = true
					repo = p.Dir
					break
				}
			}
			if foundOperator && repo == "" {
				work, werr := ownerWorkDir(m.stateDir)
				if werr != nil {
					return "", &protocol.Error{Code: protocol.CodeBadParams, Message: "cannot resolve workdir: " + werr.Error(), Hint: "pass --repo <dir>"}
				}
				repo = filepath.Join(work, "operator")
			}
		}
		if repo == "" {
			return "", &protocol.Error{Code: protocol.CodeBadParams, Message: `no repo specified and no "operator" project found`, Hint: "pass --repo <dir>"}
		}
	}
	expanded := repo
	if expanded == "~" || strings.HasPrefix(expanded, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("cannot expand ~ in %q", repo), Hint: "pass an absolute --repo <dir>"}
		}
		expanded = expandHome(expanded, home)
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("invalid repo %q: %v", repo, err), Hint: "pass --repo <dir>"}
	}
	abs = filepath.Clean(abs)
	fi, err := os.Stat(abs)
	if err != nil || !fi.IsDir() {
		return "", &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("repo %q is not an existing directory", repo), Hint: "pass --repo <dir>"}
	}
	return abs, nil
}

func (m *Store) newReleaseGrantProposal(f *flow) ReleaseGrant {
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(fmt.Sprintf("authz: random: %v", err))
	}
	ttl := m.releaseGrantTTL
	if ttl <= 0 || ttl > ReleaseGrantTTL {
		ttl = ReleaseGrantTTL
	}
	now := m.clock().UTC()
	format := time.RFC3339
	if ttl < time.Second {
		format = time.RFC3339Nano
	} else {
		now = now.Truncate(time.Second)
	}
	return ReleaseGrant{
		ID:          "rg-" + hex.EncodeToString(raw[:]),
		IssuedAt:    now.Format(format),
		ExpiresAt:   now.Add(ttl).Format(format),
		MaxReleases: ReleaseGrantMaxReleases,
		Used:        0,
		Repo:        f.repo,
		Nonce:       randString(16),
		RPID:        f.rpID,
		Origin:      f.origin,
	}
}

func (m *Store) completeReleaseGrant(f *flow, body []byte, challenge string, proposal *ReleaseGrant) error {
	if proposal == nil {
		return errors.New("no open release grant proposal: ask for options first")
	}
	if m.nodeID == "" {
		return errors.New("this node has no node id to bind a release grant")
	}
	var a Assertion
	if err := json.Unmarshal(body, &a); err != nil {
		return err
	}
	if err := m.useAssertion(a, challenge, f.rpID, f.origin); err != nil {
		return err
	}
	g := *proposal
	g.Used = 0
	g.Assertion = a
	if err := m.saveReleaseGrant(g, ""); err != nil {
		return err
	}
	f.mu.Lock()
	f.releaseGrant = g.status()
	f.mu.Unlock()
	return nil
}

// saveReleaseGrant writes g as the standing grant and logs it signed; door names a device approval, empty for the passkey.
func (m *Store) saveReleaseGrant(g ReleaseGrant, door string) error {
	m.grantMu.Lock()
	m.mu.Lock()
	err := atomicfile.WriteJSON(m.releaseGrantPath(), g, 0o600)
	m.mu.Unlock()
	m.grantMu.Unlock()
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("release grant %s signed for %s, expires %s", g.ID, g.Repo, g.ExpiresAt)
	if door != "" {
		msg += ", door " + door
	}
	_ = m.logger.Log(telemetry.Entry{Time: m.clock(), Level: "info", Msg: msg, Op: "authz.release_grant", Status: "signed", Trace: telemetry.NewTrace()})
	return nil
}

func (m *Store) loadValidReleaseGrantLocked(now time.Time) (*ReleaseGrant, string) {
	if m.stateDir == "" || m.nodeID == "" {
		return nil, "no node state"
	}
	b, err := os.ReadFile(m.releaseGrantPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, "no active release grant"
	}
	if err != nil {
		return nil, "cannot read grant"
	}
	var g ReleaseGrant
	if err := json.Unmarshal(b, &g); err != nil {
		return nil, "malformed grant"
	}
	if g.MaxReleases != ReleaseGrantMaxReleases {
		return nil, "invalid max_releases"
	}
	issued, err1 := time.Parse(time.RFC3339Nano, g.IssuedAt)
	exp, err2 := time.Parse(time.RFC3339Nano, g.ExpiresAt)
	if err1 != nil || err2 != nil {
		return nil, "invalid timestamps"
	}
	if ttl := exp.Sub(issued); ttl <= 0 || ttl > ReleaseGrantTTL {
		return nil, "invalid ttl"
	}
	if !now.Before(exp) {
		return nil, "expired"
	}
	if g.Used < 0 || g.Used >= g.MaxReleases {
		return nil, "release cap reached"
	}
	if g.Repo == "" || !filepath.IsAbs(g.Repo) {
		return nil, "invalid repo"
	}
	if !strings.HasPrefix(g.ApprovedBy, "human:") && !m.verifyReleaseGrantAssertion(g) {
		return nil, "invalid signature"
	}
	return &g, ""
}

func (m *Store) verifyReleaseGrantAssertion(g ReleaseGrant) bool {
	doc, err := m.readPasskeys()
	if err != nil {
		return false
	}
	_, _, err = verifyStoredAssertion(doc, g.Assertion, ReleaseGrantChallenge(m.nodeID, g), g.RPID, g.Origin)
	return err == nil
}

// GrantAskOptions opens the signing of a pending release-grant ask: it proposes the grant for the page's host name
// and returns the challenge the owner's passkey must sign. A later call replaces the proposal. ok is false when id
// is not a pending release-grant ask.
func (m *Store) GrantAskOptions(id, rpID, origin string) (challenge string, ok bool) {
	m.mu.Lock()
	_, p := m.findAskLocked(id)
	m.mu.Unlock()
	if p == nil || p.grantRepo == "" {
		return "", false
	}
	f := &flow{repo: p.grantRepo, rpID: rpID, origin: origin}
	proposal := m.newReleaseGrantProposal(f)
	f.proposal, f.challenge = &proposal, ReleaseGrantChallenge(m.nodeID, proposal)
	m.mu.Lock()
	p.grant = f
	m.mu.Unlock()
	return f.challenge, true
}

// SignGrantAsk spends the proposal of a release-grant ask on the owner's passkey assertion: it writes the grant
// and ends the ask yes. ok is false when id is not a pending release-grant ask; the proposal is spent either way.
func (m *Store) SignGrantAsk(id string, assertion []byte) (ok bool, err error) {
	m.mu.Lock()
	var f *flow
	if _, a := m.findAskLocked(id); a != nil && a.grantRepo != "" {
		ok, f, a.grant = true, a.grant, nil
	}
	m.mu.Unlock()
	if !ok {
		return false, nil
	}
	if f == nil {
		return true, errors.New("no open release grant proposal: ask for options first")
	}
	if err := m.completeReleaseGrant(f, assertion, f.challenge, f.proposal); err != nil {
		return true, err
	}
	return true, m.finishAsk(id, AskYes, "passkey")
}

// ApproveGrantAsk approves a pending release-grant ask for the direct-admitted human device label: it writes a grant
// with ApprovedBy "human:"+label and no assertion, and ends the ask yes. ok is false when id is not a pending
// release-grant ask; nothing changes then.
func (m *Store) ApproveGrantAsk(id, label string) (ok bool, err error) {
	m.mu.Lock()
	var repo string
	if _, a := m.findAskLocked(id); a != nil {
		repo = a.grantRepo
	}
	m.mu.Unlock()
	if repo == "" {
		return false, nil
	}
	if m.nodeID == "" {
		return true, errors.New("this node has no node id to bind a release grant")
	}
	door := "human:" + label
	g := m.newReleaseGrantProposal(&flow{repo: repo})
	g.ApprovedBy = door
	if err := m.saveReleaseGrant(g, door); err != nil {
		return true, err
	}
	return true, m.finishAsk(id, AskYes, door)
}

// ReleaseGrantStatus returns the active standing release grant, or nil when none is active or valid.
func (m *Store) ReleaseGrantStatus() *ReleaseGrantStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, _ := m.loadValidReleaseGrantLocked(m.clock())
	if g == nil {
		return nil
	}
	return g.status()
}

// RevokeReleaseGrant deletes any standing release grant file.
func (m *Store) RevokeReleaseGrant(door string) (bool, error) {
	m.grantMu.Lock()
	defer m.grantMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stateDir == "" {
		return false, nil
	}
	err := os.Remove(m.releaseGrantPath())
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_ = m.logger.Log(telemetry.Entry{
		Time: m.clock(), Level: "info",
		Msg: "release grant revoked, door " + door,
		Op:  "authz.release_grant", Status: "revoked", Trace: telemetry.NewTrace(),
	})
	return true, nil
}

// TryUseReleaseGrant checks whether an owner.allow request for op release add satisfies the active
// owner-approved standing grant and all guards. Any failure logs fallback, leaves used unchanged,
// and returns false so the caller falls through to BeginAsk.
func (m *Store) TryUseReleaseGrant(ctx context.Context, caller protocol.Caller, params json.RawMessage, trace string) bool {
	command, files, ok := parseReleaseAddParams(params)
	if !ok {
		return false
	}

	fallback := func(reason string) bool {
		_ = m.logger.Log(telemetry.Entry{
			Time: m.clock(), Level: "info",
			Msg: fmt.Sprintf("release grant fallback (%s): %s", reason, command),
			Op:  "authz.release_grant", Status: "fallback", Trace: trace, Session: caller.Session,
		})
		return false
	}

	m.grantMu.Lock()
	defer m.grantMu.Unlock()

	m.mu.Lock()
	g, reason := m.loadValidReleaseGrantLocked(m.clock())
	hook := m.releaseGrantHook
	m.mu.Unlock()
	if g == nil {
		return fallback(reason)
	}
	if hook == nil {
		return fallback("notifier not configured")
	}

	var commit string
	for _, path := range files {
		c, ok := release.CommitOf(install.BuiltVersion(path))
		if !ok {
			return fallback("unclean or missing build stamp")
		}
		if commit == "" {
			commit = c
		} else if c != commit {
			return fallback("mismatched build commits")
		}
	}
	if err := release.FetchOriginMain(ctx, m.stateDir); err != nil {
		return fallback(err.Error())
	}
	fullCommit, err := release.CheckOnOriginMain(ctx, g.Repo, commit)
	if err != nil {
		return fallback(err.Error())
	}

	use := ReleaseGrantUse{
		GrantID:     g.ID,
		Used:        g.Used + 1,
		MaxReleases: g.MaxReleases,
		Commit:      fullCommit,
		Command:     command,
	}
	if err := hook(use); err != nil {
		return fallback("notify: " + err.Error())
	}

	m.mu.Lock()
	g.Used++
	err = atomicfile.WriteJSON(m.releaseGrantPath(), *g, 0o600)
	m.mu.Unlock()
	if err != nil {
		return fallback("write grant: " + err.Error())
	}

	_ = m.logger.Log(telemetry.Entry{
		Time: m.clock(), Level: "info",
		Msg: fmt.Sprintf("release grant %s used (%d/%d) for %s (%s)", use.GrantID, use.Used, use.MaxReleases, command, use.Commit[:12]),
		Op:  "authz.release_grant", Status: "used", Trace: trace, Session: caller.Session,
	})
	return true
}
