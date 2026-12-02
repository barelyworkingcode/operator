package cloudhv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/vminit"
)

const buildahBin = "buildah"

// image is an image's record beside its ext4 file: what Docker keeps as image metadata.
type image struct {
	Ref    string            `json:"ref"`
	Labels map[string]string `json:"labels,omitempty"`
	Env    []string          `json:"env,omitempty"` // the image's ENV lines, handed to the guest's node in the seed
	Built  time.Time         `json:"built"`
}

var refUnsafe = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// imageBase is the file name of an image ref without its extension: op-worker:abc becomes op-worker_abc.
func imageBase(ref string) string { return refUnsafe.ReplaceAllString(ref, "_") }

func (r *Runtime) imageFile(ref string) string {
	return filepath.Join(r.dir, "images", imageBase(ref)+".ext4")
}

func (r *Runtime) imageMeta(ref string) string {
	return filepath.Join(r.dir, "images", imageBase(ref)+".json")
}

func (r *Runtime) readImage(ref string) (image, error) {
	var im image
	b, err := os.ReadFile(r.imageMeta(ref))
	if errors.Is(err, os.ErrNotExist) {
		return im, notFound("image", ref)
	}
	if err != nil {
		return im, err
	}
	if err := json.Unmarshal(b, &im); err != nil || im.Ref != ref {
		return im, fmt.Errorf("the record of image %s is not readable", ref)
	}
	if _, err := os.Stat(r.imageFile(ref)); err != nil {
		return im, notFound("image", ref)
	}
	return im, nil
}

// Build builds the Containerfile with buildah, then writes the image's root filesystem to a read-only
// ext4 file with mke2fs -d inside buildah's user namespace, so files keep the owners the image gives them.
// No Docker daemon is involved, and the working container is removed whatever happens.
func (r *Runtime) Build(ctx context.Context, spec container.BuildSpec) error {
	if err := r.Check(ctx); err != nil {
		return err
	}
	out := spec.Output
	if out == nil {
		out = io.Discard
	}
	args := []string{"build", "--file", spec.File, "--tag", spec.Tag}
	if spec.NoCache {
		args = append(args, "--no-cache")
	}
	keys := make([]string, 0, len(spec.Labels))
	for k := range spec.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--label", k+"="+spec.Labels[k])
	}
	if err := r.run(ctx, out, buildahBin, append(args, spec.ContextDir)...); err != nil {
		return err
	}
	defer func() { _ = r.run(context.WithoutCancel(ctx), io.Discard, buildahBin, "rmi", spec.Tag) }()
	var inspectOut bytes.Buffer
	if err := r.run(ctx, &inspectOut, buildahBin, "inspect", "--type", "image", spec.Tag); err != nil {
		return err
	}
	var inspected struct {
		OCIv1 struct {
			Config struct {
				Env []string `json:"Env"`
			} `json:"config"`
		} `json:"OCIv1"`
	}
	if err := json.Unmarshal(inspectOut.Bytes(), &inspected); err != nil {
		return &Error{Op: "build", Msg: "cannot read the image's ENV: " + err.Error()}
	}
	env := inspected.OCIv1.Config.Env
	mke2fs, err := r.findMke2fs()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(r.dir, "images"), 0o700); err != nil {
		return err
	}
	final := r.imageFile(spec.Tag)
	tmp := final + ".tmp"
	defer os.Remove(tmp)
	if err := r.run(ctx, out, buildahBin, "unshare", "sh", "-euc", exportScript, "sh", spec.Tag, tmp, mke2fs); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		return err
	}
	return atomicfile.WriteJSON(r.imageMeta(spec.Tag), image{Ref: spec.Tag, Labels: spec.Labels, Env: env, Built: time.Now().UTC()}, 0o644)
}

// exportScript runs in buildah's user namespace: $1 the image, $2 the ext4 to write, $3 mke2fs.
// The file gets half again the tree's size and 128 MiB for the filesystem's own data.
const exportScript = `cid=$(buildah from "$1")
trap 'buildah umount "$cid" >/dev/null 2>&1 || true; buildah rm "$cid" >/dev/null 2>&1 || true' EXIT
mnt=$(buildah mount "$cid")
used=$(du -sm "$mnt" | cut -f1)
rm -f "$2"
truncate -s "$((used + used / 2 + 128))M" "$2"
"$3" -q -t ext4 -O ^has_journal -L op-root -d "$mnt" "$2"`

func (r *Runtime) ImageExists(_ context.Context, ref string) (bool, error) {
	_, err := r.readImage(ref)
	if errors.Is(err, container.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (r *Runtime) ImageLabels(_ context.Context, ref string) (map[string]string, error) {
	im, err := r.readImage(ref)
	return im.Labels, err
}

func (r *Runtime) ImageRefs(context.Context) ([]string, error) {
	images, err := r.images()
	var refs []string
	for _, im := range images {
		refs = append(refs, im.Ref)
	}
	return refs, err
}

func (r *Runtime) images() ([]image, error) {
	entries, err := os.ReadDir(filepath.Join(r.dir, "images"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []image
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(r.dir, "images", e.Name()))
		if err != nil {
			continue
		}
		var im image
		if json.Unmarshal(b, &im) == nil && im.Ref != "" {
			out = append(out, im)
		}
	}
	return out, nil
}

// RemoveImage removes an image no VM was made from; one in use is refused, as Docker refuses it.
func (r *Runtime) RemoveImage(_ context.Context, ref string) error {
	if _, err := r.readImage(ref); err != nil {
		return err
	}
	insts, err := r.instances()
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(insts, func(in instance) bool { return in.Image == ref }); i >= 0 {
		return &Error{Op: "rmi", Msg: fmt.Sprintf("image %s is in use by VM %s", ref, insts[i].Name)}
	}
	if err := os.Remove(r.imageFile(ref)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Remove(r.imageMeta(ref))
}

// newDisk makes a sparse ext4 file of size bytes, filled from dir when dir is not "".
func (r *Runtime) newDisk(ctx context.Context, path string, size int64, dir string, extra ...string) error {
	mke2fs, err := r.findMke2fs()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = f.Truncate(size)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	args := []string{"-q", "-F", "-t", "ext4"}
	if dir != "" {
		args = append(args, "-O", "^has_journal", "-d", dir)
	}
	args = append(append(args, extra...), path)
	return r.run(ctx, io.Discard, mke2fs, args...)
}

// snapshot makes a read-only disk of a host folder, as it is now. The guest's node runs as dev, whose uid is not
// the host account's, and the host folder may be private (op-node.service runs with UMask=0077): so the disk is
// made from a copy in which every folder is 0755 and every file 0644 (0755 if executable), in a 0700 folder of
// the VM's own folder, removed once the disk is written. The host folder's own modes are left as they are.
func (r *Runtime) snapshot(ctx context.Context, src, out string) error {
	tmp, err := os.MkdirTemp(filepath.Dir(out), "snapshot-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	tree := filepath.Join(tmp, "tree")
	used, err := readableCopy(src, tree)
	if err != nil {
		return &Error{Op: "create", Msg: "cannot copy the folder to mount: " + err.Error()}
	}
	return r.newDisk(ctx, out, used+used/2+(64<<20), tree, "-E", "root_owner=1000:1000")
}

// readableCopy copies the tree at src to dst with modes anyone may read, and returns about how many bytes it takes.
// Symbolic links are copied as links; other special files are left out.
func readableCopy(src, dst string) (int64, error) {
	var used int64
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		used += 4096
		switch {
		case d.IsDir():
			if err := os.Mkdir(to, 0o755); err != nil {
				return err
			}
			return os.Chmod(to, 0o755)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(target, to)
		case d.Type().IsRegular():
			fi, err := d.Info()
			if err != nil {
				return err
			}
			mode := fs.FileMode(0o644)
			if fi.Mode()&0o111 != 0 {
				mode = 0o755
			}
			used += fi.Size()
			return copyFile(path, to, mode)
		}
		return nil
	})
	return used, err
}

func copyFile(from, to string, mode fs.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(to, mode)
}

// writeSeedDisk makes seed.img, the read-only seed disk of one boot. The seed's plain file lives only in a
// 0700 folder of the VM's own 0700 folder, and only until the disk is written.
func (r *Runtime) writeSeedDisk(ctx context.Context, name string, seed vminit.Seed) error {
	img := r.file(name, "seed.img")
	_ = os.Remove(img)
	tmp, err := os.MkdirTemp(r.instanceDir(name), "seed-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.MkdirAll(filepath.Join(tmp, filepath.Dir(vminit.SeedFile)), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(seed)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, vminit.SeedFile), b, 0o400); err != nil {
		return err
	}
	return r.newDisk(ctx, img, 8<<20, tmp)
}

func (r *Runtime) findMke2fs() (string, error) {
	if p, err := r.host.lookPath("mke2fs"); err == nil {
		return p, nil
	}
	for _, p := range []string{"/usr/sbin/mke2fs", "/sbin/mke2fs"} {
		if r.host.stat(p) == nil {
			return p, nil
		}
	}
	return "", notInstalled("mke2fs")
}

// run runs a tool with its output to out; a failure carries the last line of its stderr.
func (r *Runtime) run(ctx context.Context, out io.Writer, bin string, args ...string) error {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdout = out
	cmd.Stderr = io.MultiWriter(&stderr, writerOr(out))
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return notInstalled(bin)
		}
		lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
		return &Error{Op: filepath.Base(bin), Msg: fmt.Sprintf("%v: %s", err, strings.TrimSpace(lines[len(lines)-1]))}
	}
	return nil
}

// writerOr keeps a tool's stderr out of a buffer meant for its stdout alone.
func writerOr(out io.Writer) io.Writer {
	if _, ok := out.(*bytes.Buffer); ok {
		return io.Discard
	}
	return out
}
