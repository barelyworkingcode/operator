package page

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// asset is one static file ready to send: its bytes, a strong validator, and a gzip form with its own validator.
type asset struct {
	body, gz   []byte
	tag, gzTag string
}

// compressible lists the extensions worth compressing; images are already compressed.
var compressible = map[string]bool{".html": true, ".js": true, ".mjs": true, ".css": true}

func newAsset(name string, b []byte) *asset {
	sum := sha256.Sum256(b)
	h := hex.EncodeToString(sum[:16])
	a := &asset{body: b, tag: `"` + h + `"`}
	if !compressible[path.Ext(name)] {
		return a
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = zw.Write(b)
	if zw.Close() == nil && buf.Len() < len(b) {
		a.gz, a.gzTag = buf.Bytes(), `"`+h+`-gzip"`
	}
	return a
}

var (
	builtOnce sync.Once
	built     map[string]*asset
)

// loadAsset returns the file. The embedded files cannot change while the node runs, so each is hashed and
// compressed once, on first use. OP_PAGE_DIR files are read and hashed on every request: an edit shows at once.
func loadAsset(name string) (*asset, bool) {
	if os.Getenv(dirEnv) != "" {
		b, err := fs.ReadFile(staticFS(), name)
		if err != nil {
			return nil, false
		}
		return newAsset(name, b), true
	}
	builtOnce.Do(func() {
		built = map[string]*asset{}
		root := staticFS()
		_ = fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if b, err := fs.ReadFile(root, p); err == nil {
					built[p] = newAsset(p, b)
				}
			}
			return nil
		})
	})
	a, ok := built[name]
	return a, ok
}

// acceptsGzip reads Accept-Encoding: gzip with a quality above zero.
func acceptsGzip(r *http.Request) bool {
	for _, v := range r.Header.Values("Accept-Encoding") {
		for _, part := range strings.Split(v, ",") {
			enc, params, _ := strings.Cut(strings.TrimSpace(part), ";")
			if !strings.EqualFold(strings.TrimSpace(enc), "gzip") {
				continue
			}
			q := 1.0
			if v, ok := strings.CutPrefix(strings.ReplaceAll(strings.ToLower(params), " ", ""), "q="); ok {
				q, _ = strconv.ParseFloat(v, 64)
			}
			return q > 0
		}
	}
	return false
}

// serveFile sends a static file. It holds no key, so a browser may keep it, but only after it asks the
// server again (no-cache) and only that browser (private). A sign-in answer or the manifest is never sent here.
func serveFile(w http.ResponseWriter, r *http.Request, name string) {
	if !fs.ValidPath(name) || name == "." {
		http.NotFound(w, r)
		return
	}
	a, ok := loadAsset(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "private, no-cache")
	h.Set("Vary", "Accept-Encoding")
	body, tag := a.body, a.tag
	if a.gz != nil && acceptsGzip(r) {
		body, tag = a.gz, a.gzTag
		h.Set("Content-Encoding", "gzip")
	}
	h.Set("ETag", tag)
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		h.Set("Content-Type", ct)
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}
