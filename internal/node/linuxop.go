package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/install"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/release"
)

const linuxOpPrefix = "op-linux-"

var archName = regexp.MustCompile(`^[a-z0-9]+$`)

// finishKept checks the whole file at tmp (an ELF for linux/arch, stamped with version) and renames it over
// dst. changed is false, and tmp stays for the caller to remove, when dst already holds sum.
func finishKept(tmp, dst, arch, version, sum string) (changed bool, perr *protocol.Error) {
	folder := "make " + filepath.Dir(dst) + " writable for the account that runs this node"
	if err := os.Chmod(tmp, 0o755); err != nil {
		return false, upgradeFailed(folder, "cannot make %s executable: %v", tmp, err)
	}
	if err := install.CheckLinuxOp(tmp, arch, version); err != nil {
		return false, upgradeFailed("build it with scripts/build.sh, at the version this node runs", "%v", err)
	}
	if cur, have, err := install.Open(dst); err == nil {
		cur.Close()
		if have == sum {
			return false, nil
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		return false, upgradeFailed(folder, "cannot rename %s to %s: %v", tmp, dst, err)
	}
	return true, nil
}

// RefreshLinux replaces each op-linux-<arch> this node keeps beside its op with the build of the row for
// Only a release that is the version this node runs applies: a kept build must carry the stamp of the op that builds images.
// that arch when the SHA-256 differs. It never adds an arch, never waits for an idle node and never
// restarts it: a build is checked as a whole file and renamed. open gives the bytes of a platform.
// A failure leaves the old file; the errors of all archs are joined.
func (s *SelfUpgrade) RefreshLinux(ctx context.Context, rows []release.Row, open func(ctx context.Context, platform string) (io.ReadCloser, error)) error {
	u, err := s.upgrader()
	if err != nil || u.self == "" {
		return err
	}
	var errs []error
	for _, row := range rows {
		if row.Version != buildinfo.Version {
			continue // a kept build is stamped with the version this node runs
		}
		arch, ok := strings.CutPrefix(row.Platform, "linux-")
		if !ok || !archName.MatchString(arch) {
			continue
		}
		if err := u.refreshKept(ctx, arch, row, open); err != nil {
			errs = append(errs, fmt.Errorf("release %s %s: %w", row.Platform, row.Version, err))
		}
	}
	return errors.Join(errs...)
}

func (u *upgrader) refreshKept(ctx context.Context, arch string, row release.Row, open func(context.Context, string) (io.ReadCloser, error)) error {
	dst := filepath.Join(filepath.Dir(u.self), linuxOpPrefix+arch)
	if fi, err := os.Stat(dst); err != nil || !fi.Mode().IsRegular() {
		return nil // this node keeps no such build
	}
	if sum, err := fileSum(dst); err == nil && sum == row.SHA256 {
		return nil
	}
	if row.Size <= 0 || row.Size > maxBuildBytes {
		return fmt.Errorf("size %d is not a build", row.Size)
	}
	if _, busy := u.linuxBusy.LoadOrStore(arch, struct{}{}); busy {
		return nil // another refresh of that arch is running; the next round looks again
	}
	defer u.linuxBusy.Delete(arch)
	tmp := dst + newSuffix
	defer os.Remove(tmp)
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("cannot remove %s: %v", tmp, err)
	}
	rc, err := open(ctx, row.Platform)
	if err != nil {
		return err
	}
	defer rc.Close()
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return fmt.Errorf("cannot write %s: %v", tmp, err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(rc, row.Size+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	sum := hex.EncodeToString(h.Sum(nil))
	switch {
	case err != nil:
		return err
	case n != row.Size:
		return fmt.Errorf("size %d, want %d", n, row.Size)
	case sum != row.SHA256:
		return fmt.Errorf("sha256 %s, want %s", sum, row.SHA256)
	}
	if _, perr := finishKept(tmp, dst, arch, row.Version, sum); perr != nil {
		return errors.New(perr.Message)
	}
	return nil
}
