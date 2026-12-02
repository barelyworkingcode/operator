package page

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"
	"time"

	"barelyworkingcode/operator/internal/telemetry"
)

// assetFlags opens without blocking, so a file swapped for a FIFO after the stat cannot hold the handler.
const assetFlags = os.O_RDONLY | syscall.O_NONBLOCK

// mockupCSP sandboxes a mockup document: it runs script but is cross-site to the page, so it carries no cookie and
// reaches no page API. It may load only its own files, inline script and style, and data: and blob: media. connect-src,
// frame-src, object-src, base-uri and form-action do not fall back to default-src for all browsers, so each is named.
const mockupCSP = "sandbox allow-scripts; default-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' data: blob:; font-src 'self' data:; connect-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

var mockupTokenRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

var mockupTypes = map[string]string{
	".html": "text/html", ".htm": "text/html", ".css": "text/css", ".js": "text/javascript", ".mjs": "text/javascript",
	".json": "application/json", ".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif", ".ico": "image/x-icon",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
	".txt": "text/plain", ".md": "text/plain", ".mp4": "video/mp4", ".webm": "video/webm", ".mp3": "audio/mpeg", ".wav": "audio/wav",
}

// mockupContentType comes from the extension alone, never from the bytes.
func mockupContentType(name string) string {
	t, ok := mockupTypes[strings.ToLower(path.Ext(name))]
	if !ok {
		return "application/octet-stream"
	}
	if strings.HasPrefix(t, "text/") || t == "application/json" || t == "image/svg+xml" {
		t += "; charset=utf-8"
	}
	return t
}

// mockupComponentOK is false for a path component a mockup may never name (D14 and the dot rule).
func mockupComponentOK(c string) bool {
	if c == "" || c[0] == '.' || strings.HasSuffix(c, ".") || strings.HasSuffix(c, " ") {
		return false
	}
	for _, r := range c {
		if r == '\\' || r == ':' || r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// mockupFilePath turns the part of the request path after the slug into a relative file name. ok is false for a
// refused path.
func mockupFilePath(rest string) (string, bool) {
	if rest == "" || strings.HasSuffix(rest, "/") {
		rest += mockupIndex
	}
	for _, c := range strings.Split(rest, "/") {
		if !mockupComponentOK(c) {
			return "", false
		}
	}
	return rest, true
}

func setMockupHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", mockupCSP)
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Del("Set-Cookie")
}

func (s *Service) refuseMockup(w http.ResponseWriter, slug, reason string, status int, body string) {
	e := telemetry.Entry{Time: time.Now(), Level: "warn", Msg: "page mockup refused: " + reason, Op: "page.mockup.refused", Status: "error", Error: reason, Trace: telemetry.NewTrace()}
	if ValidMockupSlug(slug) {
		e.Msg += " (" + slug + ")"
	}
	_ = s.opts.Logger.Log(e)
	http.Error(w, body, status)
}

// serveMockup answers GET /mockups/<token>/<slug>/<path>. The token is the only credential; the cookie is not read.
func (s *Service) serveMockup(w http.ResponseWriter, r *http.Request) {
	setMockupHeaders(w)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		s.refuseMockup(w, "", "method", http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, MockupRoute), "/", 3)
	pane, ok := mockupPane{}, false
	if mockupTokenRe.MatchString(parts[0]) {
		pane, ok = s.mockups.lookup(parts[0], s.now())
	}
	if !ok {
		s.refuseMockup(w, "", "token", http.StatusUnauthorized, "this mockup link has ended; tap Reload in the pane")
		return
	}
	if len(parts) < 2 || parts[1] != pane.Slug {
		s.refuseMockup(w, pane.Slug, "slug", http.StatusNotFound, "not found")
		return
	}
	rest := ""
	if len(parts) == 3 {
		rest = parts[2]
	}
	rel, ok := mockupFilePath(rest)
	if !ok {
		s.refuseMockup(w, pane.Slug, "path", http.StatusNotFound, "not found")
		return
	}
	chief, mock, err := s.mockupRoots(pane.Slug)
	if err != nil {
		s.refuseMockup(w, pane.Slug, "folder", http.StatusNotFound, "not found")
		return
	}
	defer chief.Close()
	defer mock.Close()
	// D6: a link anywhere on the path is refused, even one that stays inside the folder.
	comps := strings.Split(rel, "/")
	var before os.FileInfo
	for i := range comps {
		before, err = mock.Lstat(strings.Join(comps[:i+1], "/"))
		if err != nil || before.Mode()&fs.ModeSymlink != 0 {
			s.refuseMockup(w, pane.Slug, "missing or link", http.StatusNotFound, "not found")
			return
		}
	}
	if !before.Mode().IsRegular() {
		s.refuseMockup(w, pane.Slug, "not a plain file", http.StatusNotFound, "not found")
		return
	}
	f, err := mock.OpenFile(rel, assetFlags, 0)
	if err != nil {
		s.refuseMockup(w, pane.Slug, "open", http.StatusNotFound, "not found")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(before, st) {
		s.refuseMockup(w, pane.Slug, "changed", http.StatusNotFound, "not found")
		return
	}
	if st.Size() > MockupFileCap {
		s.refuseMockup(w, pane.Slug, "too large", http.StatusRequestEntityTooLarge, "file too large")
		return
	}
	ctype := mockupContentType(rel)
	w.Header().Set("Content-Type", ctype)
	if strings.HasPrefix(ctype, "text/html") {
		b, err := io.ReadAll(io.LimitReader(f, MockupFileCap+1))
		if err != nil || len(b) > MockupFileCap {
			s.refuseMockup(w, pane.Slug, "read", http.StatusNotFound, "not found")
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(withMockupTheme(b)))
		return
	}
	http.ServeContent(w, r, "", time.Time{}, f)
}

// mockupThemeLight and mockupThemeDark are the page's palette (page.css :root) as variables a mockup may use. The frame
// is cross-site, so it cannot read the page's theme; it follows the same system light or dark setting the page does.
const mockupThemeLight = "--bg:#eef0f2;--surface:#fbfbfc;--sunk:#e4e7ea;--line:#d3d8dd;--fg:#1b2228;--muted:#5d6872;--accent:#2d5f73;"
const mockupThemeDark = "--bg:#0f1316;--surface:#171c20;--sunk:#12171a;--line:#283037;--fg:#dde3e8;--muted:#8b97a1;--accent:#7fb3c7;"

// mockupThemeStyle sits first in the document, so any style the author writes later wins. The colours go on body with no
// specificity and never on html: a non-transparent html background stops an author's body background from filling the frame.
const mockupThemeStyle = "<style>:root{color-scheme:light dark;" + mockupThemeLight + "}" +
	"@media (prefers-color-scheme:dark){:root{" + mockupThemeDark + "}}" +
	":where(body){background:var(--bg);color:var(--fg)}</style>"

var mockupHeadRe = regexp.MustCompile(`(?i)<head(?:\s[^>]*)?>`)
var mockupHTMLRe = regexp.MustCompile(`(?i)<html(?:\s[^>]*)?>`)
var mockupDoctypeRe = regexp.MustCompile(`(?i)^\s*<!doctype[^>]*>`)

// withMockupTheme puts the default style at the top of head. With no head tag it goes after the html tag, else after the
// doctype (never before it, which would force quirks mode), else first.
func withMockupTheme(b []byte) []byte {
	at := 0
	for _, re := range []*regexp.Regexp{mockupHeadRe, mockupHTMLRe, mockupDoctypeRe} {
		if loc := re.FindIndex(b); loc != nil {
			at = loc[1]
			break
		}
	}
	out := make([]byte, 0, len(b)+len(mockupThemeStyle))
	out = append(out, b[:at]...)
	out = append(out, mockupThemeStyle...)
	return append(out, b[at:]...)
}
