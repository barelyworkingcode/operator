package mcp

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/chiefpin"
)

const GrantFileName = "mcp-grants.json"

const (
	AccessWrite = "write"
	AccessRead  = "read"
)

// CredentialPrefix starts every project credential; the rest is 256 random bits in hex.
const CredentialPrefix = "opmcp_"

var credentialPattern = regexp.MustCompile(`^opmcp_[0-9a-f]{64}$`)

var ErrNoCredential = errors.New("the project has no credential")

// Rule is one grant: the tools of one MCP a project may use, and how.
type Rule struct {
	MCP     string              `json:"mcp"`
	Tools   []string            `json:"tools"`
	Access  string              `json:"access"`
	Context map[string][]string `json:"context,omitempty"`
}

var contextKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func ValidContext(c map[string][]string) error {
	for key, values := range c {
		if !contextKey.MatchString(key) {
			return fmt.Errorf("%w: context keys must match %s", ErrInvalid, contextKey)
		}
		if len(values) == 0 {
			return fmt.Errorf("%w: context key %q needs at least one value", ErrInvalid, key)
		}
		for _, value := range values {
			if len(value) == 0 || len(value) > 256 || !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
				return fmt.Errorf("%w: context key %q needs values of 1 to 256 UTF-8 bytes without control characters", ErrInvalid, key)
			}
		}
	}
	return nil
}

// ProjectGrants is one project's rules and the hash of its credential. The plaintext is never stored.
type ProjectGrants struct {
	Name           string `json:"name"`
	CredentialHash string `json:"credential_hash"`
	Rules          []Rule `json:"rules"`
}

type GrantFile struct {
	Projects []ProjectGrants `json:"projects"`
}

// GrantChange is a project's rules before and after a change. Credential holds the plaintext of a
// credential this change minted or rotated, once; it is empty otherwise.
type GrantChange struct {
	Project    string `json:"project"`
	Before     []Rule `json:"before"`
	After      []Rule `json:"after"`
	Credential string `json:"credential,omitempty"`
}

// gate orders a change of the grants against the check of a call. Every change holds it for writing;
// Service holds it for reading from the check to the end of the record, so once a change has returned
// no call that started later sees the old rules.
var gate sync.RWMutex

func grantPath(stateDir string) string { return filepath.Join(stateDir, GrantFileName) }

func loadGrants(stateDir string) (GrantFile, error) {
	data, err := os.ReadFile(grantPath(stateDir))
	if errors.Is(err, fs.ErrNotExist) {
		return GrantFile{Projects: []ProjectGrants{}}, nil
	}
	if err != nil {
		return GrantFile{}, fmt.Errorf("read %s: %w", grantPath(stateDir), err)
	}
	var f GrantFile
	if err := json.Unmarshal(data, &f); err != nil {
		return GrantFile{}, fmt.Errorf("%s: invalid grant file", grantPath(stateDir))
	}
	for _, project := range f.Projects {
		for _, rule := range project.Rules {
			if err := ValidContext(rule.Context); err != nil {
				return GrantFile{}, fmt.Errorf("%s: %v", grantPath(stateDir), err)
			}
		}
	}
	if f.Projects == nil {
		f.Projects = []ProjectGrants{}
	}
	return f, nil
}

func saveGrants(stateDir string, f GrantFile) error {
	return atomicfile.WriteJSON(grantPath(stateDir), f, 0o600)
}

func (f *GrantFile) find(project string) *ProjectGrants {
	for i := range f.Projects {
		if f.Projects[i].Name == project {
			return &f.Projects[i]
		}
	}
	return nil
}

func copyRules(rules []Rule) []Rule {
	out := make([]Rule, len(rules))
	for i, r := range rules {
		out[i] = r
		out[i].Tools = slices.Clone(r.Tools)
		if r.Context != nil {
			out[i].Context = make(map[string][]string, len(r.Context))
			for key, values := range r.Context {
				out[i].Context[key] = slices.Clone(values)
			}
		}
	}
	return out
}

// HashCredential is the hex SHA-256 of a credential: the only form node1 keeps.
func HashCredential(credential string) string {
	sum := sha256.Sum256([]byte(credential))
	return hex.EncodeToString(sum[:])
}

func mintCredential() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("mint a credential: %w", err)
	}
	return CredentialPrefix + hex.EncodeToString(b[:]), nil
}

// Grant replaces the project's rule for the MCP with one naming exactly these tools. The first grant of
// a project mints its credential and returns the plaintext in the change, this once.
func Grant(stateDir, project, mcp string, tools []string, access string, context map[string][]string) (GrantChange, error) {
	if access != AccessWrite && access != AccessRead {
		return GrantChange{}, fmt.Errorf("%w: access is %q or %q", ErrInvalid, AccessWrite, AccessRead)
	}
	if len(tools) == 0 {
		return GrantChange{}, fmt.Errorf("%w: a rule needs at least one tool", ErrInvalid)
	}
	if err := ValidContext(context); err != nil {
		return GrantChange{}, err
	}
	gate.Lock()
	defer gate.Unlock()
	f, err := loadGrants(stateDir)
	if err != nil {
		return GrantChange{}, err
	}
	pg := f.find(project)
	if pg == nil {
		f.Projects = append(f.Projects, ProjectGrants{Name: project, Rules: []Rule{}})
		pg = &f.Projects[len(f.Projects)-1]
	}
	ch := GrantChange{Project: project, Before: copyRules(pg.Rules)}
	if pg.CredentialHash == "" {
		if ch.Credential, err = mintCredential(); err != nil {
			return GrantChange{}, err
		}
		pg.CredentialHash = HashCredential(ch.Credential)
	}
	rule := Rule{MCP: mcp, Tools: tools, Access: access, Context: context}
	if i := slices.IndexFunc(pg.Rules, func(r Rule) bool { return r.MCP == mcp }); i >= 0 {
		pg.Rules[i] = rule
	} else {
		pg.Rules = append(pg.Rules, rule)
	}
	ch.After = copyRules(pg.Rules)
	if err := saveGrants(stateDir, f); err != nil {
		return GrantChange{}, err
	}
	return ch, nil
}

// Revoke removes the project's rule for the MCP; it is ErrNotFound when there is none. The credential stays.
func Revoke(stateDir, project, mcp string) (GrantChange, error) {
	gate.Lock()
	defer gate.Unlock()
	f, err := loadGrants(stateDir)
	if err != nil {
		return GrantChange{}, err
	}
	pg := f.find(project)
	if pg == nil || !slices.ContainsFunc(pg.Rules, func(r Rule) bool { return r.MCP == mcp }) {
		return GrantChange{}, fmt.Errorf("project %q has no grant for mcp %q: %w", project, mcp, ErrNotFound)
	}
	ch := GrantChange{Project: project, Before: copyRules(pg.Rules)}
	pg.Rules = slices.DeleteFunc(pg.Rules, func(r Rule) bool { return r.MCP == mcp })
	ch.After = copyRules(pg.Rules)
	return ch, saveGrants(stateDir, f)
}

// Rotate replaces the project's credential and returns the new plaintext, this once. The old one stops
// working when the file is written. A project that was never granted has none to rotate.
func Rotate(stateDir, project string) (string, error) {
	gate.Lock()
	defer gate.Unlock()
	f, err := loadGrants(stateDir)
	if err != nil {
		return "", err
	}
	pg := f.find(project)
	if pg == nil || pg.CredentialHash == "" {
		return "", fmt.Errorf("project %q: %w", project, ErrNoCredential)
	}
	cred, err := mintCredential()
	if err != nil {
		return "", err
	}
	pg.CredentialHash = HashCredential(cred)
	return cred, saveGrants(stateDir, f)
}

// Grants lists the project's rules. It never returns the hash.
func Grants(stateDir, project string) ([]Rule, error) {
	f, err := loadGrants(stateDir)
	if err != nil {
		return nil, err
	}
	if pg := f.find(project); pg != nil {
		return copyRules(pg.Rules), nil
	}
	return []Rule{}, nil
}

// Resolve names the project a credential belongs to. The project comes from the credential alone.
func Resolve(stateDir, credential string) (string, bool) {
	if !credentialPattern.MatchString(credential) {
		return "", false
	}
	f, err := loadGrants(stateDir)
	if err != nil {
		return "", false
	}
	want := []byte(HashCredential(credential))
	found := ""
	for _, pg := range f.Projects {
		if pg.CredentialHash != "" && subtle.ConstantTimeCompare([]byte(pg.CredentialHash), want) == 1 {
			found = pg.Name
		}
	}
	return found, found != ""
}

// DropProject removes a project's rules and its credential, and records it. It is a no-op for a project
// with no grants. project.Remove calls it before it removes the project. err means nothing was dropped;
// recErr means the grants are gone but the record failed, and the caller logs it and carries on.
func DropProject(stateDir, name string) (recErr, err error) {
	gate.Lock()
	defer gate.Unlock()
	f, err := loadGrants(stateDir)
	if err != nil {
		return nil, err
	}
	if f.find(name) == nil {
		return nil, nil
	}
	f.Projects = slices.DeleteFunc(f.Projects, func(p ProjectGrants) bool { return p.Name == name })
	if err := saveGrants(stateDir, f); err != nil {
		return nil, err
	}
	// A narrowing is never held back by the record.
	return Record(stateDir, RecordEntry{Kind: KindDrop, Project: name, Who: "project rm"}), nil
}

// DropMCP removes every project's rule for the MCP, so a later MCP of the same name inherits nothing.
// It returns the projects that lost a rule. err means nothing was dropped; recErr means the rules are
// gone but a record failed, and the caller logs it and carries on.
func DropMCP(stateDir, mcp, who string) (hit []string, recErr, err error) {
	gate.Lock()
	defer gate.Unlock()
	f, err := loadGrants(stateDir)
	if err != nil {
		return nil, nil, err
	}
	for i := range f.Projects {
		pg := &f.Projects[i]
		before := len(pg.Rules)
		pg.Rules = slices.DeleteFunc(pg.Rules, func(r Rule) bool { return r.MCP == mcp })
		if len(pg.Rules) != before {
			hit = append(hit, pg.Name)
		}
	}
	if len(hit) == 0 {
		return nil, nil, nil
	}
	if err := saveGrants(stateDir, f); err != nil {
		return nil, nil, err
	}
	for _, p := range hit {
		recErr = errors.Join(recErr, Record(stateDir, RecordEntry{Kind: KindDrop, Project: p, MCP: mcp, Who: who}))
	}
	return hit, recErr, nil
}

// GrantedMCPs names the MCPs a project may use: from the chief's copy on a pinned node, else from this node's rules.
func GrantedMCPs(stateDir, project string) ([]string, error) {
	if _, ok, err := chiefpin.Pinned(stateDir); err == nil && ok {
		return slices.Clone(chiefpin.Held().MCPGrants[project]), nil
	}
	rules, err := Grants(stateDir, project)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(rules))
	for _, r := range rules {
		names = append(names, r.MCP)
	}
	return names, nil
}
