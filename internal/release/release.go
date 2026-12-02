// Package release is the store of op builds a chief node serves to the nodes that pull from it: the
// latest build per platform, one file each, and a list of their versions and checksums.
package release

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
)

const (
	dirName  = "releases"
	listFile = "releases.json"
)

// Row is one release: the build of a platform, without its bytes.
type Row struct {
	Platform string    `json:"platform"` // <os>-<arch>
	Version  string    `json:"version"`
	SHA256   string    `json:"sha256"`
	Size     int64     `json:"size"`
	AddedAt  time.Time `json:"added_at"`
}

var nameRE = regexp.MustCompile(`^op-([a-z0-9]+)-([a-z0-9]+?)(\.exe)?$`)

// PlatformOf is the platform a build file name (op-<os>-<arch>, with .exe on windows) stands for.
func PlatformOf(name string) (string, error) {
	m := nameRE.FindStringSubmatch(name)
	if m == nil || (m[1] == "windows") != (m[3] != "") {
		return "", fmt.Errorf("%s is not named op-<os>-<arch> (op-windows-<arch>.exe on windows)", name)
	}
	return m[1] + "-" + m[2], nil
}

// FileName is the name the store keeps a platform's build under.
func FileName(platform string) string {
	if strings.HasPrefix(platform, "windows-") {
		return "op-" + platform + ".exe"
	}
	return "op-" + platform
}

// Store is the releases folder of a state folder.
type Store struct{ dir string }

func New(stateDir string) *Store { return &Store{dir: filepath.Join(stateDir, dirName)} }

// List is every release, sorted by platform. It is empty when none was added.
func (s *Store) List() ([]Row, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, listFile))
	if errors.Is(err, fs.ErrNotExist) {
		return []Row{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the release list: %w", err)
	}
	var f struct {
		Releases []Row `json:"releases"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s is not valid: %w", filepath.Join(s.dir, listFile), err)
	}
	if f.Releases == nil {
		f.Releases = []Row{}
	}
	return f.Releases, nil
}

// Find is the row of a platform, and false when there is none.
func (s *Store) Find(platform string) (Row, bool, error) {
	rows, err := s.List()
	if err != nil {
		return Row{}, false, err
	}
	i := slices.IndexFunc(rows, func(r Row) bool { return r.Platform == platform })
	if i < 0 {
		return Row{}, false, nil
	}
	return rows[i], true, nil
}

// Open is the file of a platform's release.
func (s *Store) Open(platform string) (*os.File, error) {
	return os.Open(filepath.Join(s.dir, FileName(platform)))
}

// Add copies the file at src in as the release of platform, replacing the one it held. The file is
// complete under its name before the list names it.
func (s *Store) Add(src, platform, version string, now time.Time) (Row, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return Row{}, fmt.Errorf("create %s: %w", s.dir, err)
	}
	dest := filepath.Join(s.dir, FileName(platform))
	tmp := dest + ".new"
	sum, size, err := copyTo(src, tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return Row{}, err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return Row{}, fmt.Errorf("place %s: %w", dest, err)
	}
	row := Row{Platform: platform, Version: version, SHA256: sum, Size: size, AddedAt: now.UTC().Truncate(time.Second)}
	rows, err := s.List()
	if err != nil {
		return Row{}, err
	}
	rows = slices.DeleteFunc(rows, func(r Row) bool { return r.Platform == platform })
	rows = append(rows, row)
	slices.SortFunc(rows, func(a, b Row) int { return strings.Compare(a.Platform, b.Platform) })
	if err := atomicfile.WriteJSON(filepath.Join(s.dir, listFile), struct {
		Releases []Row `json:"releases"`
	}{rows}, 0o600); err != nil {
		return Row{}, err
	}
	return row, nil
}

func copyTo(src, dest string) (sum string, size int64, err error) {
	in, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return "", 0, fmt.Errorf("write %s: %w", dest, err)
	}
	h := sha256.New()
	size, err = io.Copy(io.MultiWriter(out, h), in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", 0, fmt.Errorf("copy %s to %s: %w", src, dest, err)
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}
