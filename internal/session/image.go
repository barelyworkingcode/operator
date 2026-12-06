package session

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // registers GIF for image.DecodeConfig, which reads the header only
	_ "image/jpeg" // registers JPEG for image.DecodeConfig
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// The node never decodes pixels: a small file can inflate to a huge picture. Sizes come from
// headers, and the type and completeness from the bytes. The harness decodes.
const (
	MaxImages      = 4
	MaxImageBytes  = 700 << 10 // all images of one message together, and so each image
	MaxImageSide   = 8000      // pixels, width or height
	MaxImagePixels = 25_000_000

	imagesDir = "images"
)

const (
	typePNG  = "image/png"
	typeJPEG = "image/jpeg"
	typeGIF  = "image/gif"
	typeWebP = "image/webp"
)

// ImageParams is one image of a send. Name is a label only; the node ignores any type key.
type ImageParams struct {
	Name string `json:"name"`
	Data []byte `json:"data"`

	badData bool // the base64 did not decode; check 3 reports it with the label
}

// UnmarshalJSON keeps a bad base64 string from failing the whole request, so the refusal names the image.
func (p *ImageParams) UnmarshalJSON(b []byte) error {
	var raw struct {
		Name string `json:"name"`
		Data string `json:"data"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	p.Name, p.Data, p.badData = raw.Name, nil, false
	data, err := base64.StdEncoding.DecodeString(raw.Data)
	if err != nil {
		p.badData = true
		return nil
	}
	p.Data = data
	return nil
}

// ImageInfo is what the node stored; it holds no path.
type ImageInfo struct {
	ID    string `json:"id"`   // "m-000003-1": the message id, a dash, the 1-based position
	Name  string `json:"name"` // the sanitised label
	Type  string `json:"type"` // image/png | image/jpeg | image/gif | image/webp, from the bytes
	Bytes int    `json:"bytes"`
}

// ImageRef is an ImageInfo as kept in inbox/ and sent/; File is relative to the session folder.
type ImageRef struct {
	ImageInfo
	File string `json:"file"`
}

func imageInfos(refs []ImageRef) []ImageInfo {
	if len(refs) == 0 {
		return nil
	}
	out := make([]ImageInfo, len(refs))
	for i, r := range refs {
		out[i] = r.ImageInfo
	}
	return out
}

type imageKind struct{ mime, ext, label string }

var (
	kindPNG       = imageKind{typePNG, "png", "PNG"}
	kindJPEG      = imageKind{typeJPEG, "jpg", "JPEG"}
	kindGIF       = imageKind{typeGIF, "gif", "GIF"}
	kindWebP      = imageKind{typeWebP, "webp", "WebP"}
	allImageKinds = []imageKind{kindPNG, kindJPEG, kindGIF, kindWebP}
)

// sniffKind decides the type from the first bytes alone. ok is false for every other type.
func sniffKind(b []byte) (imageKind, bool) {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return kindPNG, true
	case bytes.HasPrefix(b, []byte{0xFF, 0xD8, 0xFF}):
		return kindJPEG, true
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return kindGIF, true
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return kindWebP, true
	}
	return imageKind{}, false
}

// imageDims checks that the file is complete and reads its size from the headers. ok is false
// for a file that is cut short, damaged, or declares a side of 0.
func imageDims(k imageKind, b []byte) (w, h uint64, ok bool) {
	switch k {
	case kindPNG:
		w, h, ok = pngDims(b)
	case kindJPEG:
		if len(b) < 4 || b[len(b)-2] != 0xFF || b[len(b)-1] != 0xD9 {
			return 0, 0, false
		}
		w, h, ok = configDims(b, "jpeg")
	case kindGIF:
		if b[len(b)-1] != 0x3B {
			return 0, 0, false
		}
		w, h, ok = configDims(b, "gif")
	case kindWebP:
		w, h, ok = webpDims(b)
	}
	return w, h, ok && w > 0 && h > 0
}

func configDims(b []byte, format string) (w, h uint64, ok bool) {
	cfg, got, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || got != format || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, false
	}
	return uint64(cfg.Width), uint64(cfg.Height), true
}

// pngDims walks the chunk lengths without reading any chunk's data.
func pngDims(b []byte) (w, h uint64, ok bool) {
	const sig = 8
	pos, idat, last := sig, false, ""
	for pos < len(b) {
		if len(b)-pos < 12 {
			return 0, 0, false
		}
		n := uint64(binary.BigEndian.Uint32(b[pos:]))
		typ := string(b[pos+4 : pos+8])
		if pos == sig {
			if typ != "IHDR" || n != 13 {
				return 0, 0, false
			}
		}
		end := uint64(pos) + 12 + n
		if end > uint64(len(b)) {
			return 0, 0, false
		}
		switch typ {
		case "IHDR":
			if pos != sig {
				return 0, 0, false
			}
			w = uint64(binary.BigEndian.Uint32(b[pos+8:]))
			h = uint64(binary.BigEndian.Uint32(b[pos+12:]))
		case "IDAT":
			idat = true
		case "IEND":
			if n != 0 || end != uint64(len(b)) {
				return 0, 0, false
			}
		}
		last = typ
		pos = int(end)
	}
	return w, h, last == "IEND" && idat
}

// webpDims reads the RIFF header and the first chunk's size fields by hand; the standard library has no WebP decoder.
func webpDims(b []byte) (w, h uint64, ok bool) {
	if len(b) < 20 || uint64(binary.LittleEndian.Uint32(b[4:])) != uint64(len(b)-8) {
		return 0, 0, false
	}
	typ := string(b[12:16])
	n := uint64(binary.LittleEndian.Uint32(b[16:]))
	if 20+n > uint64(len(b)) {
		return 0, 0, false
	}
	p := b[20 : 20+n]
	switch typ {
	case "VP8X":
		if len(p) < 10 {
			return 0, 0, false
		}
		w = uint64(p[4]) | uint64(p[5])<<8 | uint64(p[6])<<16 + 1
		h = uint64(p[7]) | uint64(p[8])<<8 | uint64(p[9])<<16 + 1
		return w, h, true
	case "VP8L":
		if len(p) < 5 || p[0] != 0x2F {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(p[1:5])
		return uint64(bits&0x3FFF) + 1, uint64(bits>>14&0x3FFF) + 1, true
	case "VP8 ":
		if len(p) < 10 || p[0]&1 != 0 || p[3] != 0x9D || p[4] != 0x01 || p[5] != 0x2A {
			return 0, 0, false
		}
		return uint64(binary.LittleEndian.Uint16(p[6:]) & 0x3FFF), uint64(binary.LittleEndian.Uint16(p[8:]) & 0x3FFF), true
	}
	return 0, 0, false
}

func pixelsOver(w, h uint64) bool {
	return w > MaxImageSide || h > MaxImageSide || w*h > MaxImagePixels
}

// completeImage reports whether b is a known type, whole, within the size and pixel caps.
func completeImage(b []byte) (imageKind, bool) {
	k, ok := sniffKind(b)
	if !ok || len(b) > MaxAssetBytes {
		return imageKind{}, false
	}
	w, h, ok := imageDims(k, b)
	return k, ok && !pixelsOver(w, h)
}

// sanitizeLabel takes the base name after the last slash, keeps up to maxRunes runes passing allow
// (replacing others with '_'), and returns fallback when the result has only dots or spaces.
func sanitizeLabel(name string, maxRunes int, allow func(rune) bool, fallback string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	runes := 0
	for _, r := range name {
		if runes == maxRunes {
			break
		}
		if allow(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
		runes++
	}
	label := b.String()
	if strings.Trim(label, ". ") == "" {
		return fallback
	}
	return label
}

// imageLabel is the display name: after the last slash, only [A-Za-z0-9._ -], at most 64 runes.
// It is never a path and never the type.
func imageLabel(name string, n int) string {
	return sanitizeLabel(name, 64, func(r rune) bool {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("._ -", r)
	}, fmt.Sprintf("image-%d", n))
}

// checkedImage is an image that passed every check, with the label and type the node decided.
type checkedImage struct {
	label string
	kind  imageKind
	data  []byte
}

func imageRefusal(hint, format string, a ...any) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf(format, a...), Hint: hint}
}

// checkImages runs checks 2 to 7 in order, each across all images, and names the first image that fails.
// Nothing is written. The messages hold labels and numbers, never bytes.
func checkImages(imgs []ImageParams) ([]checkedImage, *protocol.Error) {
	if len(imgs) > MaxImages {
		return nil, imageRefusal("send the rest in another message",
			"a message takes at most %d images; this one has %d", MaxImages, len(imgs))
	}
	out := make([]checkedImage, len(imgs))
	total := 0
	for i, im := range imgs {
		out[i].label = imageLabel(im.Name, i+1)
		if im.badData || len(im.Data) == 0 {
			return nil, imageRefusal("the page and op send encode it; a raw client must send standard base64",
				"image %q is empty or not valid base64", out[i].label)
		}
		out[i].data = im.Data
		total += len(im.Data)
	}
	if total > MaxImageBytes {
		const hint = "scale the image down and send it again"
		if len(out) == 1 {
			return nil, imageRefusal(hint, "image %q is %d bytes; the cap is %d bytes (700 KiB) for all images in one message",
				out[0].label, total, MaxImageBytes)
		}
		return nil, imageRefusal(hint, "the images are %d bytes in all; the cap is %d bytes (700 KiB) for all images in one message",
			total, MaxImageBytes)
	}
	for i := range out {
		k, ok := sniffKind(out[i].data)
		if !ok {
			return nil, imageRefusal("convert it to PNG or JPEG",
				"image %q is not a PNG, JPEG, GIF or WebP image; the node takes only those four types, checked from the bytes, not the name", out[i].label)
		}
		out[i].kind = k
	}
	dims := make([][2]uint64, len(out))
	for i := range out {
		w, h, ok := imageDims(out[i].kind, out[i].data)
		if !ok {
			return nil, imageRefusal("save the image again and send it again",
				"image %q is cut short or damaged (%s)", out[i].label, out[i].kind.label)
		}
		dims[i] = [2]uint64{w, h}
	}
	for i := range out {
		if pixelsOver(dims[i][0], dims[i][1]) {
			return nil, imageRefusal("scale the image down and send it again",
				"image %q is %d by %d pixels; the cap is %d pixels a side and %d pixels in all",
				out[i].label, dims[i][0], dims[i][1], MaxImageSide, MaxImagePixels)
		}
	}
	return out, nil
}

// storeImages writes the images of message id under the record's lock held by the caller. On
// failure it removes what it wrote.
func (r *Record) storeImages(id string, imgs []checkedImage) ([]ImageRef, error) {
	dir := filepath.Join(r.dir, imagesDir)
	if err := os.Mkdir(dir, dirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("create the images folder of %s: %w", r.meta.Name, err)
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("the images folder of %s is not a folder", r.meta.Name)
	}
	refs := make([]ImageRef, 0, len(imgs))
	for i, im := range imgs {
		ref := ImageRef{ImageInfo: ImageInfo{
			ID: fmt.Sprintf("%s-%d", id, i+1), Name: im.label, Type: im.kind.mime, Bytes: len(im.data),
		}}
		ref.File = path.Join(imagesDir, ref.ID+"."+im.kind.ext)
		if err := writeImageFile(filepath.Join(r.dir, filepath.FromSlash(ref.File)), im.data); err != nil {
			removeImageFiles(r.dir, refs)
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

func removeImageFiles(dir string, refs []ImageRef) {
	for _, ref := range refs {
		_ = os.Remove(filepath.Join(dir, filepath.FromSlash(ref.File)))
	}
}

// removeMessageImages removes the images of a message that will not be delivered.
func removeMessageImages(dir, id string) {
	matches, _ := filepath.Glob(filepath.Join(dir, imagesDir, id+"-?.*"))
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

var imageIDForm = regexp.MustCompile(`^m-[0-9]{6}-[1-4]$`)

type ImageGetParams struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

type ImageResult struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Bytes int    `json:"bytes"`
	Data  []byte `json:"data"`
}

// image answers one stored image. The path is built from the session folder, the id and one of
// the four extensions; nothing from the caller is joined into it.
func (m *Manager) image(_ context.Context, req serve.Request) (any, error) {
	var p ImageGetParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" || !imageIDForm.MatchString(p.ID) {
		return nil, badParams(`image params are {"name", "id"}; id is like m-000003-1`)
	}
	rec, _, err := m.Lookup(p.Name)
	if err != nil {
		return nil, err
	}
	data, err := readStoredImage(rec.Dir(), p.ID)
	if err != nil {
		return nil, err
	}
	k, ok := completeImage(data)
	if !ok {
		return nil, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("stored image %s is not a valid PNG, JPEG, GIF or WebP file", p.ID),
			Hint: "send the image again",
		}
	}
	return ImageResult{ID: p.ID, Name: storedImageName(rec.Dir(), p.ID), Type: k.mime, Bytes: len(data), Data: data}, nil
}

// readStoredImage opens the file that holds id: a regular file, not a link, of at most MaxImageBytes.
func readStoredImage(dir, id string) ([]byte, error) {
	for _, k := range allImageKinds {
		file := filepath.Join(dir, imagesDir, id+"."+k.ext)
		fi, err := os.Lstat(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		bad := func(why string) error {
			return &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("stored image %s %s", id, why), Hint: "send the image again"}
		}
		if err != nil || !fi.Mode().IsRegular() {
			return nil, bad("is not a regular file")
		}
		if fi.Size() > MaxImageBytes {
			return nil, bad("is over the size cap")
		}
		f, err := os.Open(file)
		if err != nil {
			return nil, bad("cannot be read")
		}
		defer f.Close()
		if now, err := f.Stat(); err != nil || !os.SameFile(fi, now) {
			return nil, bad("changed while it was read")
		}
		data, err := io.ReadAll(io.LimitReader(f, MaxImageBytes+1))
		if err != nil {
			return nil, bad("cannot be read")
		}
		if len(data) > MaxImageBytes {
			return nil, bad("is over the size cap")
		}
		return data, nil
	}
	return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("no stored image %s", id), Hint: "run: op assets <session>"}
}

// storedImageName is the label kept with the message, else the position. id has passed imageIDForm.
func storedImageName(dir, id string) string {
	msgID, pos := id[:len(id)-2], id[len(id)-1:]
	for _, sub := range []string{sentDir, inboxDir} {
		var msg Message
		if readJSON(filepath.Join(dir, sub, msgID+".json"), &msg) != nil {
			continue
		}
		for _, ref := range msg.Images {
			if ref.ID == id {
				return ref.Name
			}
		}
	}
	return "image-" + pos
}

func writeImageFile(file string, data []byte) error {
	return atomicfile.Write(file, data, fileMode)
}
