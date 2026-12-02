package fleet

import (
	"context"
	"errors"
	"io"
	"runtime"
	"slices"
	"strings"

	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/release"
	"barelyworkingcode/operator/internal/zero"
)

// Upgrader holds a build this node fetched from its chief until the node can swap it in.
type Upgrader interface {
	Stage(ctx context.Context, row release.Row, open func(context.Context) (io.ReadCloser, error)) error
	// Waiting is the version of a staged build that has not started its swap; empty when none.
	Waiting() string
	SkipReason(version string) string
	// RefreshLinux replaces the op-linux-<arch> builds the node keeps with the rows' builds when they differ.
	RefreshLinux(ctx context.Context, rows []release.Row, open func(ctx context.Context, platform string) (io.ReadCloser, error)) error
}

// checkRelease is the release step of a pull: it refreshes the kept Linux builds. The first check since
// start ends only after it, so the ready gate holds until then. The build for this platform is staged
// by stageZero before the pull.
//
// Release state: checked flips once, at the end of the first checkRelease since the process started, and is
// never reset; a chief change does not re-arm it, because the ready gate is per boot, not per chief.
// startVer is set by the first refreshLinux (the Linux build is the running version) or stageRelease (a
// different build found) and cleared when stageRelease errs. installing holds the ready gate while
// startVer != "" and either !checked or the swap has not started (Upgrade.Waiting() == startVer).
// rebuilt is the one-shot for the first template rebuild.
func (s *Service) checkRelease(ctx context.Context, zc *zero.Client) error {
	rerr := s.refreshLinux(ctx, zc)
	s.mu.Lock()
	s.checked = true
	s.mu.Unlock()
	return rerr
}

// linuxPlatforms are the Linux targets scripts/build.sh makes, so all a chief's store can hold.
var linuxPlatforms = []string{"linux-amd64", "linux-arm64"}

// zero reaches the chief through Protocol Zero; nil (after one warn fleet.zero line) when Options.Zero is nil or errs.
func (s *Service) zero(ctx context.Context) *zero.Client {
	if s.o.Zero == nil {
		return nil
	}
	zc, err := s.o.Zero(ctx)
	if err != nil {
		s.log("warn", "fleet.zero", "error", err.Error())
		return nil
	}
	return zc
}

// refreshLinux brings the kept Linux builds to the chief's releases, read through Protocol Zero, for the
// releases that are the version this node runs. On the first check since start it holds the ready gate while it works.
func (s *Service) refreshLinux(ctx context.Context, zc *zero.Client) error {
	if s.o.Upgrade == nil || zc == nil {
		return nil
	}
	var rows []release.Row
	var errs []error
	for _, platform := range linuxPlatforms {
		row, ok, err := zc.Head(ctx, platform)
		if err != nil {
			errs = append(errs, err)
		} else if ok {
			rows = append(rows, row)
		}
	}
	s.mu.Lock()
	if !s.checked && s.startVer == "" && runsRelease(rows) {
		s.startVer = buildinfo.Version
	}
	s.mu.Unlock()
	return errors.Join(append(errs, s.o.Upgrade.RefreshLinux(ctx, rows, zc.Open))...)
}

// stageZero reads the chief's build for this platform through Protocol Zero and stages it. A nil zc is not
// an error: the node keeps the op it runs.
func (s *Service) stageZero(ctx context.Context, zc *zero.Client) (string, error) {
	if zc == nil || s.o.Upgrade == nil {
		return "", nil
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	row, ok, err := zc.Head(ctx, platform)
	if err != nil {
		return "", err
	}
	if !ok {
		return "no release for " + platform, nil
	}
	return s.stageRelease(ctx, row, func(ctx context.Context) (io.ReadCloser, error) { return zc.Open(ctx, platform) })
}

// stageRelease takes the build of row when its version differs from this op's, and holds it for the swap.
// The first call since start also marks the version it found for the ready gate.
func (s *Service) stageRelease(ctx context.Context, row release.Row, open func(context.Context) (io.ReadCloser, error)) (note string, err error) {
	if s.o.Upgrade == nil {
		return "", nil
	}
	s.mu.Lock()
	first := !s.checked
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if err != nil {
			s.startVer = ""
		}
		s.mu.Unlock()
	}()
	if row.Version == buildinfo.Version {
		return "op " + buildinfo.Version + " up to date", nil
	}
	if first {
		s.mu.Lock()
		s.startVer = row.Version
		s.mu.Unlock()
	}
	if err := s.o.Upgrade.Stage(ctx, row, open); err != nil {
		return "", err
	}
	if s.o.WakeUpgrade != nil {
		s.o.WakeUpgrade()
	}
	if s.o.Upgrade.Waiting() == row.Version {
		return "staged op " + row.Version, nil
	}
	return s.o.Upgrade.SkipReason(row.Version), nil
}

// installing is the version this node installs before it takes work: the first release check since
// start found a build, and the swap has not started. It is empty on every later check.
func (s *Service) installing() string {
	s.mu.Lock()
	v, checked := s.startVer, s.checked
	s.mu.Unlock()
	if v == "" || s.o.Upgrade == nil {
		return ""
	}
	if _, ok, _ := chiefpin.Pinned(s.o.StateDir); !ok {
		return ""
	}
	if !checked || s.o.Upgrade.Waiting() == v {
		return v
	}
	return ""
}

// runsRelease reports that a Linux release is the version this node runs.
func runsRelease(rows []release.Row) bool {
	return slices.ContainsFunc(rows, func(r release.Row) bool {
		return strings.HasPrefix(r.Platform, "linux-") && r.Version == buildinfo.Version
	})
}

// StageOwn is stageRelease for the node that holds the store: the row for this platform comes from the
// store and the build is copied from it, not fetched. A node that pulls from a chief has no store of its own.
func (s *Service) StageOwn(ctx context.Context) error {
	err := errors.Join(s.stageOwn(ctx), s.refreshOwnLinux(ctx))
	if err == nil && !chiefpin.IsContainerNode() && s.srv != nil && slices.Contains(s.srv.NodeRoles(), protocol.NodeRoleChief) {
		s.maybeRebuild(false, false)
	}
	return err
}

func (s *Service) refreshOwnLinux(ctx context.Context) error {
	if s.o.Upgrade == nil {
		return nil
	}
	if _, pinned, _ := chiefpin.Pinned(s.o.StateDir); pinned {
		return nil
	}
	store := release.New(s.o.StateDir)
	rows, err := store.List()
	if err != nil {
		return err
	}
	return s.o.Upgrade.RefreshLinux(ctx, rows, func(_ context.Context, platform string) (io.ReadCloser, error) { return store.Open(platform) })
}

func (s *Service) stageOwn(ctx context.Context) error {
	if s.o.Upgrade == nil {
		return nil
	}
	if _, pinned, _ := chiefpin.Pinned(s.o.StateDir); pinned {
		return nil
	}
	store := release.New(s.o.StateDir)
	platform := runtime.GOOS + "-" + runtime.GOARCH
	row, ok, err := store.Find(platform)
	if err != nil {
		return err
	}
	if !ok || row.Version == buildinfo.Version {
		return nil
	}
	return s.o.Upgrade.Stage(ctx, row, func(context.Context) (io.ReadCloser, error) { return store.Open(platform) })
}
