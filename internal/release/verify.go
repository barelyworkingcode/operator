package release

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	gitCheckTimeout = 5 * time.Second
	gitFetchTimeout = 30 * time.Second
	fetchConfigFile = "release-fetch.json"
)

var (
	gitDescribeRE = regexp.MustCompile(`-g([0-9a-f]{7,40})$`)
	bareCommitRE  = regexp.MustCompile(`^([0-9a-f]{7,40})$`)
	fullCommitRE  = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// SignedDarwin reports whether path is a thin or fat Mach-O with a real, non-ad-hoc code signature:
// an LC_CODE_SIGNATURE SuperBlob carrying a non-empty CMS blob (slot 0x10000) and a CodeDirectory
// without CS_ADHOC. The Go linker's ad-hoc signature (CodeDirectory only, flags CS_ADHOC) fails.
// Presence only: it does not validate the CMS chain, team or timestamp.
func SignedDarwin(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return signedDarwin(b)
}

const lcCodeSignature = 0x1d

func signedDarwin(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	switch binary.BigEndian.Uint32(b[:4]) {
	case 0xfeedface:
		return hasCodeSignature(b, 0, binary.BigEndian, false)
	case 0xfeedfacf:
		return hasCodeSignature(b, 0, binary.BigEndian, true)
	case 0xcafebabe, 0xcafebabf:
		return fatHasCodeSignature(b, binary.BigEndian)
	}
	switch binary.LittleEndian.Uint32(b[:4]) {
	case 0xfeedface:
		return hasCodeSignature(b, 0, binary.LittleEndian, false)
	case 0xfeedfacf:
		return hasCodeSignature(b, 0, binary.LittleEndian, true)
	case 0xcafebabe, 0xcafebabf:
		return fatHasCodeSignature(b, binary.LittleEndian)
	}
	return false
}

func hasCodeSignature(b []byte, at int, order binary.ByteOrder, is64 bool) bool {
	header := 28
	if is64 {
		header = 32
	}
	if at+header > len(b) {
		return false
	}
	ncmds := int(order.Uint32(b[at+16 : at+20]))
	pos := at + header
	for i := 0; i < ncmds; i++ {
		if pos+8 > len(b) {
			return false
		}
		cmd := order.Uint32(b[pos : pos+4])
		size := int(order.Uint32(b[pos+4 : pos+8]))
		if size < 8 || pos+size > len(b) {
			return false
		}
		if cmd == lcCodeSignature && size >= 16 && realSignature(b, int(order.Uint32(b[pos+8:pos+12])), int(order.Uint32(b[pos+12:pos+16]))) {
			return true
		}
		pos += size
	}
	return false
}

const (
	superBlobMagic     = 0xfade0cc0
	codeDirectoryMagic = 0xfade0c02
	cmsBlobMagic       = 0xfade0b01
	csBlobTypeCMS      = 0x10000
	csFlagAdHoc        = 0x2
)

// realSignature checks the code signature SuperBlob at dataoff: a non-empty CMS blob and a
// CodeDirectory without CS_ADHOC. All SuperBlob fields are big-endian.
func realSignature(b []byte, dataoff, datasize int) bool {
	if dataoff <= 0 || datasize < 12 || dataoff+datasize > len(b) {
		return false
	}
	sb := b[dataoff : dataoff+datasize]
	if binary.BigEndian.Uint32(sb[:4]) != superBlobMagic {
		return false
	}
	length := int(binary.BigEndian.Uint32(sb[4:8]))
	count := int(binary.BigEndian.Uint32(sb[8:12]))
	if length < 12 || length > datasize || count <= 0 || 12+count*8 > length {
		return false
	}
	var hasCMS, hasCodeDirectory bool
	for i := 0; i < count; i++ {
		entry := 12 + i*8
		typ := binary.BigEndian.Uint32(sb[entry : entry+4])
		offset := int(binary.BigEndian.Uint32(sb[entry+4 : entry+8]))
		if offset < 12 || offset+8 > length {
			return false
		}
		blobLen := int(binary.BigEndian.Uint32(sb[offset+4 : offset+8]))
		if blobLen < 8 || offset+blobLen > length {
			return false
		}
		switch typ {
		case csBlobTypeCMS:
			if binary.BigEndian.Uint32(sb[offset:offset+4]) != cmsBlobMagic || blobLen <= 12 {
				return false
			}
			hasCMS = true
		case 0: // CodeDirectory
			if binary.BigEndian.Uint32(sb[offset:offset+4]) != codeDirectoryMagic || blobLen < 20 {
				return false
			}
			if binary.BigEndian.Uint32(sb[offset+12:offset+16])&csFlagAdHoc != 0 {
				return false
			}
			hasCodeDirectory = true
		}
	}
	return hasCMS && hasCodeDirectory
}

func fatHasCodeSignature(b []byte, order binary.ByteOrder) bool {
	is64 := order.Uint32(b[:4]) == 0xcafebabf
	entrySize := 20
	if is64 {
		entrySize = 32
	}
	if len(b) < 8 {
		return false
	}
	nfat := int(order.Uint32(b[4:8]))
	if nfat <= 0 || 8+nfat*entrySize > len(b) {
		return false
	}
	for i := 0; i < nfat; i++ {
		entry := 8 + i*entrySize
		var offset, size int
		if is64 {
			offset = int(order.Uint64(b[entry+8 : entry+16]))
			size = int(order.Uint64(b[entry+16 : entry+24]))
		} else {
			offset = int(order.Uint32(b[entry+8 : entry+12]))
			size = int(order.Uint32(b[entry+12 : entry+16]))
		}
		if offset <= 0 || size < 4 || offset+size > len(b) {
			return false
		}
		slice := b[offset : offset+size]
		var signed bool
		switch order.Uint32(slice[:4]) {
		case 0xfeedface:
			signed = hasCodeSignature(slice, 0, order, false)
		case 0xfeedfacf:
			signed = hasCodeSignature(slice, 0, order, true)
		default:
			// A fat slice is a thin Mach-O in the fat file's byte order.
			switch binary.LittleEndian.Uint32(slice[:4]) {
			case 0xfeedface:
				signed = hasCodeSignature(slice, 0, binary.LittleEndian, false)
			case 0xfeedfacf:
				signed = hasCodeSignature(slice, 0, binary.LittleEndian, true)
			}
		}
		if !signed {
			return false
		}
	}
	return true
}

// CommitOf extracts the commit hash from a build version stamp, rejecting empty, "dev", and "-dirty" builds.
func CommitOf(version string) (string, bool) {
	if version == "" || version == "dev" || strings.HasSuffix(version, "-dirty") {
		return "", false
	}
	if m := gitDescribeRE.FindStringSubmatch(version); m != nil {
		return m[1], true
	}
	if m := bareCommitRE.FindStringSubmatch(version); m != nil {
		return m[1], true
	}
	return "", false
}

// CheckOnOriginMain verifies locally (zero network) that commit exists in repo and is an ancestor of
// refs/remotes/origin/main. A stale local ref fails closed.
func CheckOnOriginMain(ctx context.Context, repo, commit string) (string, error) {
	if repo == "" || !bareCommitRE.MatchString(commit) {
		return "", errors.New("invalid repo or commit")
	}
	ctx, cancel := context.WithTimeout(ctx, gitCheckTimeout)
	defer cancel()
	env := cleanGitEnv()
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", "--verify", "--quiet", commit+"^{commit}")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("commit %s not found in %s: %w", commit, repo, err)
	}
	full := strings.TrimSpace(string(out))
	if !fullCommitRE.MatchString(full) {
		return "", fmt.Errorf("unexpected rev-parse output for %s", commit)
	}
	check := exec.CommandContext(ctx, "git", "-C", repo, "merge-base", "--is-ancestor", full, "refs/remotes/origin/main")
	check.Env = env
	if err := check.Run(); err != nil {
		return "", fmt.Errorf("commit %s is not on refs/remotes/origin/main: %w", full[:12], err)
	}
	return full, nil
}

func cleanGitEnv() []string {
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") {
			env = append(env, e)
		}
	}
	return env
}

type fetchConfig struct {
	Repo    string `json:"repo"`
	KeyPath string `json:"key_path"`
}

// FetchRepo returns the validated absolute repo directory from <stateDir>/release-fetch.json,
// or "" with no error when the file is absent. A present but invalid file is an error.
func FetchRepo(stateDir string) (string, error) {
	if stateDir == "" {
		return "", nil
	}
	cfgPath := filepath.Join(stateDir, fetchConfigFile)
	b, err := os.ReadFile(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", cfgPath, err)
	}
	var cfg fetchConfig
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return "", fmt.Errorf("decode %s: %w", cfgPath, err)
	}
	repo, err := expandCleanAbs(cfg.Repo)
	if err != nil {
		return "", fmt.Errorf("release-fetch repo: %w", err)
	}
	fi, err := os.Stat(repo)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("release-fetch repo %q is not an existing directory", repo)
	}
	return repo, nil
}

// FetchOriginMain refreshes refs/remotes/origin/main in the owner-configured repo when
// <stateDir>/release-fetch.json exists and the node is not a container node. The deploy key
// (when configured) is passed to ssh by path only and never read, written, copied, or logged.
func FetchOriginMain(ctx context.Context, stateDir string) error {
	if os.Getenv("OP_CONTAINER") == "1" || stateDir == "" {
		return nil
	}
	cfgPath := filepath.Join(stateDir, fetchConfigFile)
	b, err := os.ReadFile(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", cfgPath, err)
	}
	var cfg fetchConfig
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return fmt.Errorf("decode %s: %w", cfgPath, err)
	}
	repo, err := expandCleanAbs(cfg.Repo)
	if err != nil {
		return fmt.Errorf("release-fetch repo: %w", err)
	}
	fi, err := os.Stat(repo)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("release-fetch repo %q is not an existing directory", repo)
	}
	sshCmd := "false"
	if cfg.KeyPath != "" {
		keyPath, err := validateKeyPath(cfg.KeyPath)
		if err != nil {
			return fmt.Errorf("release-fetch key_path: %w", err)
		}
		sshCmd = "ssh -i '" + strings.ReplaceAll(keyPath, "'", `'\''`) + "' -o IdentitiesOnly=yes -o BatchMode=yes"
	}
	fctx, cancel := context.WithTimeout(ctx, gitFetchTimeout)
	defer cancel()
	cmd := exec.CommandContext(fctx, "git", "-C", repo, "fetch", "--quiet", "--no-tags", "origin", "refs/heads/main:refs/remotes/origin/main")
	cmd.Env = append(cleanGitEnv(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND="+sshCmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("fetch origin/main: %v: %s", err, msg)
		}
		return fmt.Errorf("fetch origin/main: %w", err)
	}
	return nil
}

func expandCleanAbs(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("empty path")
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", errors.New("cannot expand ~")
		}
		if raw == "~" {
			raw = home
		} else {
			raw = filepath.Join(home, raw[2:])
		}
	}
	if !filepath.IsAbs(raw) {
		return "", errors.New("must be an absolute path")
	}
	return filepath.Clean(raw), nil
}

func validateKeyPath(raw string) (string, error) {
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("contains control characters")
		}
	}
	p, err := expandCleanAbs(raw)
	if err != nil {
		return "", err
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return "", errors.New("must be a regular non-symlink file")
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		return "", fmt.Errorf("must be mode 0600 (got %04o)", fi.Mode().Perm())
	}
	return p, nil
}
