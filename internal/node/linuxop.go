package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/install"
	"barelyworkingcode/operator/internal/release"
)

const linuxOpPrefix = "op-linux-"

var archName = regexp.MustCompile(`^[a-z0-9]+$`)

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
	if err := downloadBuild(ctx, tmp, row, func(ctx context.Context) (io.ReadCloser, error) {
		return open(ctx, row.Platform)
	}); err != nil {
		return err
	}
	if err := install.CheckLinuxOp(tmp, arch, row.Version); err != nil {
		return err
	}
	if cur, have, err := install.Open(dst); err == nil {
		cur.Close()
		if have == row.SHA256 {
			return nil
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		return fmt.Errorf("cannot rename %s to %s: %w", tmp, dst, err)
	}
	return nil
}
