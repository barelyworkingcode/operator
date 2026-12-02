package session

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/adapter"
)

// What the node reads for a page or a CLI: a file the agent's output names, inside the session's working
// folder. The path is the agent's untrusted text. Containment is decided by an *os.Root, which checks
// every component at open time; EvalSymlinks only picks a label for a refusal and checks the state folder.
const (
	MaxAssetBytes = MaxImageBytes // one frame, as for image
	assetSniff    = 512
)

const (
	assetOK       = "ok"
	assetMissing  = "missing"
	assetTooLarge = "too_large"
	assetRefused  = "refused"
)

const (
	reasonOutside = "outside"
	reasonHidden  = "hidden"
	reasonSpecial = "special"
	reasonInvalid = "invalid"
	reasonChanged = "changed"
	reasonType    = "type"
)

// assetWhy is the fixed sentence of a refusal reason. It holds no path and no error text.
func assetWhy(state, reason string, size int64) string {
	switch state {
	case assetMissing:
		return "the file does not exist"
	case assetTooLarge:
		return fmt.Sprintf("the file is %d bytes; the cap is %d bytes (700 KiB)", size, MaxAssetBytes)
	case assetRefused:
		switch reason {
		case reasonOutside:
			return "the path is outside the session folder"
		case reasonHidden:
			return "the path is hidden"
		case reasonSpecial:
			return "the path is not a plain file"
		case reasonChanged:
			return "the file changed while it was read"
		case reasonType:
			return "the image is not a PNG, JPEG, GIF or WebP file"
		}
		return "the path is not valid"
	}
	return ""
}

// fileOutcome is what resolving one asset gave. data is set only when the caller may send it.
type fileOutcome struct {
	state, reason string
	typ           string
	size          int64
	inline        bool
	data          []byte
}

func refusal(reason string) fileOutcome { return fileOutcome{state: assetRefused, reason: reason} }

// assetFolder is the working folder of a session, opened as a Root once per request.
type assetFolder struct {
	dir      string
	stateDir string
	root     *os.Root
	openErr  error
}

func openAssetFolder(dir, stateDir string) *assetFolder {
	f := &assetFolder{dir: dir, stateDir: stateDir}
	if dir == "" {
		f.openErr = fs.ErrNotExist
		return f
	}
	f.root, f.openErr = os.OpenRoot(dir)
	return f
}

func (f *assetFolder) close() {
	if f.root != nil {
		_ = f.root.Close()
	}
}

// resolve reads the asset the candidate path names. download asks for the bytes of a file that is not an inline image.
func (f *assetFolder) resolve(candidate string, download bool) fileOutcome {
	rel, bad := f.relative(candidate)
	if bad != "" {
		return refusal(bad)
	}
	if rel == "." {
		return refusal(reasonSpecial)
	}
	if f.openErr != nil {
		if errors.Is(f.openErr, fs.ErrNotExist) {
			return fileOutcome{state: assetMissing}
		}
		return refusal(reasonInvalid)
	}
	if f.inStateFolder(rel) {
		return refusal(reasonOutside)
	}
	if f.hiddenByLink(rel) {
		return refusal(reasonHidden)
	}
	fi, err := f.root.Stat(rel)
	if err != nil {
		return f.failure(rel, err)
	}
	if !fi.Mode().IsRegular() {
		return refusal(reasonSpecial)
	}
	h, err := f.root.OpenFile(rel, assetOpenFlags, 0)
	if err != nil {
		return f.failure(rel, err)
	}
	defer h.Close()
	hi, err := h.Stat()
	if err != nil || !hi.Mode().IsRegular() || !os.SameFile(fi, hi) {
		return refusal(reasonChanged)
	}
	size := hi.Size()
	if size > MaxAssetBytes {
		return fileOutcome{state: assetTooLarge, size: size}
	}
	return readAsset(h, size, download)
}

func (f *assetFolder) failure(rel string, err error) fileOutcome {
	if errors.Is(err, fs.ErrNotExist) {
		return fileOutcome{state: assetMissing}
	}
	return refusal(f.refusedLabel(rel))
}

// refusedLabel names a refusal the Root made. It decides nothing else.
func (f *assetFolder) refusedLabel(rel string) string {
	real, err := filepath.EvalSymlinks(filepath.Join(f.dir, rel))
	if err != nil {
		if li, lerr := f.root.Lstat(rel); lerr == nil && li.Mode()&fs.ModeSymlink != 0 {
			return reasonOutside
		}
		return reasonInvalid
	}
	if base, err := filepath.EvalSymlinks(f.dir); err == nil && !within(base, real) {
		return reasonOutside
	}
	return reasonInvalid
}

// inStateFolder is policy before the open, and it may race: the Root is the guard.
func (f *assetFolder) inStateFolder(rel string) bool {
	if f.stateDir == "" {
		return false
	}
	target, err := filepath.EvalSymlinks(filepath.Join(f.dir, rel))
	if err != nil {
		return false
	}
	state, err := filepath.EvalSymlinks(f.stateDir)
	return err == nil && within(state, target)
}

// hiddenByLink is policy before the open: a symlink inside the folder must not reach a path with a dot
// component, such as .env or .git/config. It reads the resolved path relative to the resolved folder. A
// target outside the folder is the Root's to refuse, so it is not judged here. It may race, like inStateFolder.
func (f *assetFolder) hiddenByLink(rel string) bool {
	target, err := filepath.EvalSymlinks(filepath.Join(f.dir, rel))
	if err != nil {
		return false
	}
	base, err := filepath.EvalSymlinks(f.dir)
	if err != nil || !within(base, target) {
		return false
	}
	inner, err := filepath.Rel(base, target)
	return err == nil && rawComponentReason(filepath.ToSlash(inner), true) == reasonHidden
}

// within is true when p is base or lies under it, by filepath.Rel and not by prefix.
func within(base, p string) bool {
	rel, err := filepath.Rel(base, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// relative turns the candidate into a path under the folder. reason is set for a refusal. Every
// check runs on the raw text, before any Clean.
func (f *assetFolder) relative(candidate string) (rel, reason string) {
	if candidate == "" || len(candidate) > adapter.MaxAssetPath || strings.ContainsFunc(candidate, isControl) {
		return "", reasonInvalid
	}
	p := candidate
	if runtime.GOOS == "windows" {
		if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") || strings.HasPrefix(p, `\`) || strings.HasPrefix(p, "/") {
			return "", reasonOutside
		}
		if filepath.VolumeName(p) != "" && !filepath.IsAbs(p) {
			return "", reasonOutside
		}
	}
	if filepath.IsAbs(p) {
		if r := rawComponentReason(p, false); r == reasonOutside {
			return "", r
		}
		inner, ok := f.under(p)
		if !ok {
			return "", reasonOutside
		}
		p = inner
	}
	if r := rawComponentReason(p, true); r != "" {
		return "", r
	}
	return filepath.Clean(filepath.FromSlash(p)), ""
}

// under is the part of an absolute path below the folder, compared with the folder as written and resolved.
func (f *assetFolder) under(abs string) (string, bool) {
	bases := []string{f.dir}
	if real, err := filepath.EvalSymlinks(f.dir); err == nil && real != f.dir {
		bases = append(bases, real)
	}
	for _, b := range bases {
		if within(b, abs) {
			rel, err := filepath.Rel(b, abs)
			if err == nil {
				return rel, true
			}
		}
	}
	return "", false
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

func splitComponents(p string) []string {
	if runtime.GOOS == "windows" {
		return strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' })
	}
	return strings.Split(p, "/")
}

// rawComponentReason walks the components of the text as written. A ".." is outside, a leading dot is
// hidden (a lone "." is the folder itself and is skipped), and on Windows a stream, a trailing dot or
// space and a device name are invalid. With full false it reports only "..".
func rawComponentReason(p string, full bool) string {
	for _, c := range splitComponents(p) {
		switch {
		case c == "" || c == ".":
			continue
		case c == "..":
			return reasonOutside
		case !full:
			continue
		case strings.HasPrefix(c, "."):
			return reasonHidden
		case runtime.GOOS == "windows" && windowsInvalid(c):
			return reasonInvalid
		}
	}
	return ""
}

func windowsInvalid(c string) bool {
	if strings.Contains(c, ":") || strings.HasSuffix(c, ".") || strings.HasSuffix(c, " ") {
		return true
	}
	stem, _, _ := strings.Cut(c, ".")
	switch strings.ToUpper(strings.TrimRight(stem, " ")) {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	u := strings.ToUpper(strings.TrimRight(stem, " "))
	return len(u) == 4 && (strings.HasPrefix(u, "COM") || strings.HasPrefix(u, "LPT")) && u[3] >= '1' && u[3] <= '9'
}

// readAsset reads the opened handle: its first bytes decide the type, and the whole file is read only
// when it may be an inline image or the caller asked to download it. A count that differs from the
// handle's size is a file that changed.
func readAsset(h io.Reader, size int64, download bool) fileOutcome {
	buf := make([]byte, min(size, assetSniff))
	if n, err := io.ReadFull(h, buf); err != nil || int64(n) != int64(len(buf)) {
		return refusal(reasonChanged)
	}
	typ := assetType(buf, size > assetSniff)
	out := fileOutcome{state: assetOK, typ: typ, size: size}
	imageType := strings.HasPrefix(typ, "image/") && typ != "image/svg+xml"
	if !imageType && !download {
		return out
	}
	data := buf
	if size > int64(len(buf)) {
		rest, err := io.ReadAll(io.LimitReader(h, MaxAssetBytes+1-int64(len(buf))))
		if err != nil {
			return refusal(reasonChanged)
		}
		data = append(buf, rest...)
	}
	if int64(len(data)) != size {
		return refusal(reasonChanged)
	}
	if imageType {
		out.inline = completeImage(data)
	}
	if out.inline || download {
		out.data = data
	}
	return out
}

// completeImage reports whether b is a known type, whole, within the pixel caps.
func completeImage(b []byte) bool {
	k, ok := sniffKind(b)
	if !ok || len(b) > MaxAssetBytes {
		return false
	}
	w, h, ok := imageDims(k, b)
	return ok && !pixelsOver(w, h)
}

// assetType decides the type from the first bytes alone. truncated is true when the file is longer than b.
func assetType(b []byte, truncated bool) string {
	if k, ok := sniffKind(b); ok {
		return k.mime
	}
	switch {
	case bytes.HasPrefix(b, []byte("%PDF-")):
		return "application/pdf"
	case bytes.HasPrefix(b, []byte("PK\x03\x04")):
		return "application/zip"
	case !isText(b, truncated):
		return "application/octet-stream"
	case bytes.Contains(b, []byte("<svg")):
		return "image/svg+xml"
	}
	return "text/plain"
}

// isText is valid UTF-8 with no NUL; a rune cut by the end of a longer file is allowed.
func isText(b []byte, truncated bool) bool {
	if bytes.IndexByte(b, 0) >= 0 {
		return false
	}
	if truncated {
		for i := len(b) - 1; i >= 0 && i >= len(b)-3; i-- {
			if utf8.RuneStart(b[i]) {
				if !utf8.FullRune(b[i:]) {
					b = b[:i]
				}
				break
			}
		}
	}
	return utf8.Valid(b)
}
