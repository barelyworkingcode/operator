// Package install finds the op build to copy to a host.
package install

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	opbuild "barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/transport"
)

// NotFoundError lists every path Find looked at.
type NotFoundError struct {
	Platform transport.Platform
	Tried    []string
}

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("no op build for %s/%s; looked at: %s", e.Platform.OS, e.Platform.Arch, strings.Join(e.Tried, ", "))
}

// BuildName is the file scripts/build.sh writes for a platform.
func BuildName(p transport.Platform) string {
	name := "op-" + p.OS + "-" + p.Arch
	if p.OS == "windows" {
		name += ".exe"
	}
	return name
}

// Find returns the op build for p: binary when given, else BuildName beside
// self, else self when it was built for p. self is the running op, symlinks resolved.
func Find(binary, self string, p transport.Platform) (string, error) {
	if binary != "" {
		abs, err := filepath.Abs(binary)
		if err != nil {
			return "", err
		}
		fi, err := os.Stat(abs)
		if err != nil {
			return "", fmt.Errorf("cannot use --binary %s: %w", binary, errors.Unwrap(err))
		}
		if !fi.Mode().IsRegular() {
			return "", fmt.Errorf("cannot use --binary %s: not a regular file", binary)
		}
		return abs, nil
	}
	var tried []string
	if self != "" {
		beside := filepath.Join(filepath.Dir(self), BuildName(p))
		if isFile(beside) {
			return beside, nil
		}
		tried = append(tried, beside)
		if runtime.GOOS == p.OS && runtime.GOARCH == p.Arch {
			return self, nil
		}
		tried = append(tried, self+" (built for "+runtime.GOOS+"/"+runtime.GOARCH+")")
	}
	return "", &NotFoundError{Platform: p, Tried: tried}
}

// FindForImage is Find for the op a container image carries. A build beside self whose stamped
// version is not the running op's is refused: the image would carry an op that may not know the
// flags this op passes it. A running op with no stamped version (a development build) skips the check.
func FindForImage(self string, p transport.Platform) (string, error) {
	path, err := Find("", self, p)
	if err != nil || path == self || opbuild.Version == "dev" {
		return path, err
	}
	if got := BuiltVersion(path); got != opbuild.Version {
		return "", fmt.Errorf("%s is version %s and this op is %s; run: scripts/build.sh",
			path, got, opbuild.Version)
	}
	return path, nil
}

// stampKept reads the stamp so the linker keeps it in every build; an unread variable is dropped.
var stampKept = opbuild.Stamp

// stampMarker finds the stamp scripts/build.sh links in. -trimpath builds record no -ldflags in
// their build settings, so the version is read from the binary's own bytes. The pattern's source
// text has a backslash the stamp lacks, so no op carries a match for it by accident.
var stampMarker = regexp.MustCompile(`opstamp\[([^\]\x00]+)\]`)

// BuiltVersion reads the version a build was stamped with from the binary's bytes, so it works for
// a build for another OS. An unstamped or unreadable build is "dev".
func BuiltVersion(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "dev"
	}
	if m := stampMarker.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return "dev"
}

func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// Open returns the file at path rewound after hashing, with its SHA-256.
func Open(path string) (*os.File, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		f.Close()
		return nil, "", fmt.Errorf("read %s: %w", path, err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, "", err
	}
	return f, hex.EncodeToString(h.Sum(nil)), nil
}

// Placed describes the copy Place leaves at Path.
type Placed struct {
	Path, SHA256, OpVersion string
	Changed                 bool
}

const versionRunWait = 20 * time.Second

// Place makes <dir>/op a copy of src. A copy with the same SHA-256 stays as it is. Otherwise the
// bytes go to <dir>/op.new, which must run here as this OS and arch before it replaces op; a failure removes op.new.
func Place(src, dir string) (Placed, error) {
	dest := filepath.Join(dir, "op")
	f, sum, err := Open(src)
	if err != nil {
		return Placed{}, fmt.Errorf("copy %s to %s: %w", src, dest, err)
	}
	defer f.Close()
	if _, have, err := Open(dest); err == nil && have == sum {
		if v, err := runVersion(dest); err == nil {
			return Placed{Path: dest, SHA256: sum, OpVersion: v.Version}, nil
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Placed{}, fmt.Errorf("copy %s to %s: %w", src, dest, err)
	}
	tmp := dest + ".new"
	v, err := stage(f, sum, tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return Placed{}, fmt.Errorf("%w (source %s)", err, src)
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return Placed{}, fmt.Errorf("copy %s to %s: %w", src, dest, err)
	}
	return Placed{Path: dest, SHA256: sum, OpVersion: v.Version, Changed: true}, nil
}

func stage(src *os.File, sum, tmp string) (opbuild.Info, error) {
	_ = os.Remove(tmp)
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return opbuild.Info{}, fmt.Errorf("copy to %s: %w", tmp, err)
	}
	if _, err := io.Copy(out, src); err != nil {
		out.Close()
		return opbuild.Info{}, fmt.Errorf("copy to %s: %w", tmp, err)
	}
	if err := out.Chmod(0o755); err != nil {
		out.Close()
		return opbuild.Info{}, fmt.Errorf("copy to %s: %w", tmp, err)
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return opbuild.Info{}, fmt.Errorf("copy to %s: %w", tmp, err)
	}
	if err := out.Close(); err != nil {
		return opbuild.Info{}, fmt.Errorf("copy to %s: %w", tmp, err)
	}
	chk, got, err := Open(tmp)
	if err != nil {
		return opbuild.Info{}, fmt.Errorf("check %s: %w", tmp, err)
	}
	chk.Close()
	if got != sum {
		return opbuild.Info{}, fmt.Errorf("check %s: the copy differs from the source", tmp)
	}
	v, err := runVersion(tmp)
	if err != nil {
		return opbuild.Info{}, fmt.Errorf("check %s: %w", tmp, err)
	}
	if v.OS != runtime.GOOS || v.Arch != runtime.GOARCH {
		return opbuild.Info{}, fmt.Errorf("check %s: built for %s/%s, this machine is %s/%s", tmp, v.OS, v.Arch, runtime.GOOS, runtime.GOARCH)
	}
	return v, nil
}

func runVersion(path string) (opbuild.Info, error) {
	ctx, cancel := context.WithTimeout(context.Background(), versionRunWait)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version", "--json").Output()
	if err != nil {
		return opbuild.Info{}, fmt.Errorf("version --json does not run: %v", err)
	}
	var v opbuild.Info
	if err := json.Unmarshal(out, &v); err != nil || v.Version == "" {
		return opbuild.Info{}, errors.New("version --json gives no version")
	}
	return v, nil
}

// elfMachines maps a GOARCH to the ELF machine a Linux build for it carries.
var elfMachines = map[string]elf.Machine{
	"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64, "arm": elf.EM_ARM, "386": elf.EM_386,
	"riscv64": elf.EM_RISCV, "ppc64le": elf.EM_PPC64, "s390x": elf.EM_S390,
}

// CheckLinuxOp reports why the file at path is not an op for linux/arch at version: its ELF header,
// then its stamp. A version of "dev" skips the stamp, as FindForImage does. It never runs the file.
func CheckLinuxOp(path, arch, version string) error {
	machine, ok := elfMachines[arch]
	if !ok {
		return fmt.Errorf("linux/%s is not an architecture this op knows", arch)
	}
	f, err := elf.Open(path)
	if err != nil {
		return fmt.Errorf("%s is not an ELF file: %w", filepath.Base(path), err)
	}
	defer f.Close()
	if f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN || f.Machine != machine {
		return fmt.Errorf("%s is an ELF for %s, not an executable for linux/%s", filepath.Base(path), f.Machine, arch)
	}
	if version == "dev" {
		return nil
	}
	if got := BuiltVersion(path); got != version {
		return fmt.Errorf("%s is version %s and this node runs %s", filepath.Base(path), got, version)
	}
	return nil
}
