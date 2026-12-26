package page

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// Theme packs: a zip of a manifest, optional fonts and an optional backdrop, installed under <StateDir>/themes/<id>/.
// The format is documented in docs/CLI.md. A pack carries data only: allowlisted CSS custom properties, font files and
// one sandboxed backdrop document, so an installed pack cannot restyle a selector or run script in the page.

const (
	themeRoute       = "/themes/"
	themeBodyMax     = 4 << 20
	themeManifestMax = 64 << 10
	themeBackdropMax = 512 << 10
	themeFontMax     = 1 << 20
	themeFontsMax    = 4
)

// themeBackdropCSP is the policy of a pack's backdrop document: it runs script in an opaque origin and nothing else.
const themeBackdropCSP = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; connect-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

var (
	themeIDRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	themeFontRe   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}\.woff2$`)
	themeFamilyRe = regexp.MustCompile(`^[\p{L}\p{N} ._'-]{1,64}$`)
	themeValueRe  = regexp.MustCompile(`^[A-Za-z0-9#%.,()+\- ]{1,120}$`)
	themeBanned   = []string{"url(", "image(", "image-set(", "element(", "expression"}
	themeTokens   = map[string]bool{}
	themeMu       sync.Mutex
)

func init() {
	for _, t := range strings.Fields("--bg --surface --sunk --line --fg --muted --accent --focus --on-accent --code " +
		"--role-chief --role-lead --role-worker --idle --busy --needs --stalled --ended " +
		"--sans --mono --glass-tint --glass-blur --pane-radius --pane-border --pane-shadow") {
		themeTokens[t] = true
	}
}

type themeFont struct {
	Family string `json:"family"`
	File   string `json:"file"`
}

type themeManifest struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Author      string            `json:"author"`
	Version     string            `json:"version"`
	Description string            `json:"description"`
	Base        string            `json:"base"`
	Tokens      map[string]string `json:"tokens"`
	Fonts       []themeFont       `json:"fonts"`
	Backdrop    string            `json:"backdrop"`
}

type themeRowFont struct {
	Family string `json:"family"`
	URL    string `json:"url"`
}

type themeRow struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Author      string            `json:"author"`
	Version     string            `json:"version"`
	Description string            `json:"description,omitempty"`
	Base        string            `json:"base"`
	Tokens      map[string]string `json:"tokens"`
	Fonts       []themeRowFont    `json:"fonts"`
	Backdrop    string            `json:"backdrop,omitempty"`
}

type themeRefusal string

func (e themeRefusal) Error() string { return "theme pack refused: " + string(e) }

func refuse(reason string) error { return themeRefusal(reason) }

// validateTheme checks a manifest against the pack format; has reports whether the pack holds a file.
func validateTheme(raw []byte, has func(name string) bool) (themeRow, error) {
	var m themeManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return themeRow{}, refuse("theme.json is not valid")
	}
	switch {
	case !themeIDRe.MatchString(m.ID):
		return themeRow{}, refuse("id must be 1-32 characters of a-z, 0-9 and -")
	case m.Name == "" || utf8.RuneCountInString(m.Name) > 64:
		return themeRow{}, refuse("name must be 1-64 characters")
	case utf8.RuneCountInString(m.Author) > 64:
		return themeRow{}, refuse("author must be 64 characters or fewer")
	case utf8.RuneCountInString(m.Version) > 32:
		return themeRow{}, refuse("version must be 32 characters or fewer")
	case utf8.RuneCountInString(m.Description) > 120:
		return themeRow{}, refuse("description must be 120 characters or fewer")
	case m.Base != "light" && m.Base != "dark":
		return themeRow{}, refuse(`base must be "light" or "dark"`)
	}
	row := themeRow{ID: m.ID, Name: m.Name, Author: m.Author, Version: m.Version, Description: m.Description, Base: m.Base,
		Tokens: map[string]string{}, Fonts: []themeRowFont{}}
	for k, v := range m.Tokens {
		if !themeTokens[k] {
			return themeRow{}, refuse("token " + quoteShort(k) + " is not allowed")
		}
		lower := strings.ToLower(v)
		bad := !themeValueRe.MatchString(v)
		for _, b := range themeBanned {
			bad = bad || strings.Contains(lower, b)
		}
		if bad {
			return themeRow{}, refuse("value of token " + k + " is not allowed")
		}
		row.Tokens[k] = v
	}
	if len(m.Fonts) > themeFontsMax {
		return themeRow{}, refuse("at most 4 fonts are allowed")
	}
	for _, f := range m.Fonts {
		file := strings.TrimPrefix(f.File, "fonts/")
		if !themeFamilyRe.MatchString(f.Family) || file == f.File || !themeFontRe.MatchString(file) || !has(f.File) {
			return themeRow{}, refuse("font " + quoteShort(f.Family) + " is not valid or its file is missing")
		}
		row.Fonts = append(row.Fonts, themeRowFont{Family: f.Family, URL: themeRoute + m.ID + "/" + f.File})
	}
	if m.Backdrop != "" {
		if m.Backdrop != "backdrop.html" || !has("backdrop.html") {
			return themeRow{}, refuse(`backdrop must be "backdrop.html" and present in the pack`)
		}
		row.Backdrop = themeRoute + m.ID + "/backdrop.html"
	}
	return row, nil
}

func quoteShort(s string) string {
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40]) + "…"
	}
	b, _ := json.Marshal(s)
	return string(b)
}

// readThemeZip returns the manifest bytes and the files of a pack, each within its size cap.
func readThemeZip(body []byte) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, refuse("not a zip file")
	}
	files := map[string][]byte{}
	fontCount := 0
	for _, f := range zr.File {
		if f.Name == "fonts/" && f.FileInfo().IsDir() {
			continue
		}
		limit := int64(0)
		switch {
		case f.Name == "theme.json":
			limit = themeManifestMax
		case f.Name == "backdrop.html":
			limit = themeBackdropMax
		case strings.HasPrefix(f.Name, "fonts/") && themeFontRe.MatchString(strings.TrimPrefix(f.Name, "fonts/")):
			limit = themeFontMax
			if fontCount++; fontCount > themeFontsMax {
				return nil, refuse("at most 4 fonts are allowed")
			}
		default:
			return nil, refuse("file " + quoteShort(f.Name) + " is not allowed")
		}
		if _, dup := files[f.Name]; dup {
			return nil, refuse("file " + quoteShort(f.Name) + " is listed twice")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, refuse("not a zip file")
		}
		b, err := io.ReadAll(io.LimitReader(rc, limit+1))
		rc.Close()
		if err != nil {
			return nil, refuse("not a zip file")
		}
		if int64(len(b)) > limit {
			return nil, refuse("file " + quoteShort(f.Name) + " is too large")
		}
		if limit == themeFontMax && !bytes.HasPrefix(b, []byte("wOF2")) {
			return nil, refuse("file " + quoteShort(f.Name) + " is not a woff2 font")
		}
		files[f.Name] = b
	}
	if _, ok := files["theme.json"]; !ok {
		return nil, refuse("theme.json is missing")
	}
	return files, nil
}

func themesDir(s *Service) string { return filepath.Join(s.opts.StateDir, "themes") }

// installTheme unpacks the pack beside its final place and swaps it in, replacing an installed pack of the same id.
func installTheme(dir string, row themeRow, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	tmp := filepath.Join(dir, ".tmp-"+hex.EncodeToString(suffix[:]))
	defer os.RemoveAll(tmp)
	for name, b := range files {
		p := filepath.Join(tmp, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			return err
		}
	}
	final := filepath.Join(dir, row.ID)
	if err := os.RemoveAll(final); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

// listThemes returns the installed packs by id; a folder whose manifest no longer validates is skipped.
func listThemes(dir string) []themeRow {
	rows := []themeRow{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return rows
	}
	for _, e := range entries {
		if !e.IsDir() || !themeIDRe.MatchString(e.Name()) {
			continue
		}
		base := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(filepath.Join(base, "theme.json"))
		if err != nil {
			continue
		}
		row, err := validateTheme(raw, func(name string) bool {
			st, err := os.Stat(filepath.Join(base, filepath.FromSlash(name)))
			return err == nil && st.Mode().IsRegular()
		})
		if err != nil || row.ID != e.Name() {
			continue
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return rows
}

func (s *Service) serveThemes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rest := strings.TrimPrefix(r.URL.Path, themeRoute)
	dir := themesDir(s)
	switch {
	case rest == "" && r.Method == http.MethodGet:
		themeMu.Lock()
		rows := listThemes(dir)
		themeMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"themes": rows})
	case rest == "" && r.Method == http.MethodPost:
		s.installThemeRequest(w, r, dir)
	case r.Method == http.MethodDelete && themeIDRe.MatchString(rest):
		if !sameOrigin(r) {
			writeErr(w, http.StatusForbidden, "forbidden origin")
			return
		}
		themeMu.Lock()
		defer themeMu.Unlock()
		if _, err := os.Stat(filepath.Join(dir, rest, "theme.json")); err != nil {
			writeErr(w, http.StatusNotFound, "no theme pack "+rest)
			return
		}
		if err := os.RemoveAll(filepath.Join(dir, rest)); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not remove theme pack "+rest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet:
		s.serveThemeFile(w, r, dir, rest)
	default:
		http.NotFound(w, r)
	}
}

func (s *Service) installThemeRequest(w http.ResponseWriter, r *http.Request, dir string) {
	if !sameOrigin(r) {
		writeErr(w, http.StatusForbidden, "forbidden origin")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, themeBodyMax))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeErr(w, http.StatusRequestEntityTooLarge, "theme pack refused: the file is larger than 4 MiB")
		} else {
			writeErr(w, http.StatusBadRequest, "theme pack refused: the upload was cut off")
		}
		return
	}
	files, err := readThemeZip(body)
	var row themeRow
	if err == nil {
		row, err = validateTheme(files["theme.json"], func(name string) bool { _, ok := files[name]; return ok })
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	themeMu.Lock()
	defer themeMu.Unlock()
	if err := installTheme(dir, row, files); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not install theme pack "+row.ID)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"theme": row})
}

// serveThemeFile serves a pack's font, or its backdrop document, through a root on the themes folder.
func (s *Service) serveThemeFile(w http.ResponseWriter, r *http.Request, dir, rest string) {
	parts := strings.Split(rest, "/")
	h := w.Header()
	if len(parts) < 2 || !themeIDRe.MatchString(parts[0]) {
		http.NotFound(w, r)
		return
	}
	id, file := parts[0], strings.Join(parts[1:], "/")
	switch {
	case len(parts) == 2 && file == "backdrop.html":
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", themeBackdropCSP)
	case len(parts) == 3 && parts[1] == "fonts" && themeFontRe.MatchString(parts[2]):
		h.Set("Content-Type", "font/woff2")
		h.Set("Cache-Control", "private, no-cache")
	default:
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	f, err := root.Open(id + "/" + file)
	if err != nil {
		h.Del("Content-Type")
		h.Del("Content-Security-Policy")
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	_, _ = io.Copy(w, f)
}
