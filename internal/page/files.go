package page

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

const (
	FileRoute      = "/files/"
	fileTokenTTL   = time.Hour
	fileRenewBelow = 10 * time.Minute
	fileMaxPanes   = 8
	fileStatWait   = 15 * time.Second
	fileReadWait   = 30 * time.Second
	fileCapMessage = "exceeds"
)

var filePaneID = regexp.MustCompile(`^f[0-9]{1,9}$`)

// filePaneCSP lets a PDF load in the browser's viewer; every other file is served as inert text or an image.
const filePaneCSP = "sandbox; default-src 'none'; script-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
const filePanePDFCSP = "default-src 'none'; script-src 'none'; object-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

var fileTypes = map[string]string{
	".pdf": "application/pdf",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".avif": "image/avif", ".ico": "image/x-icon", ".bmp": "image/bmp", ".svg": "image/svg+xml",
}

// fileContentType comes from the extension alone, never from the bytes. Anything not a PDF or image is plain text.
func fileContentType(name string) string {
	if t, ok := fileTypes[strings.ToLower(path.Ext(name))]; ok {
		return t
	}
	return "text/plain; charset=utf-8"
}

type FileOpenParams struct {
	Host string `json:"host,omitempty"`
	Path string `json:"path"`
}

type FileOpenResult struct {
	Host    string `json:"host"`
	Path    string `json:"path"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Pane    string `json:"pane"`    // "f1", "f2", ...
	Viewers int    `json:"viewers"` // pages following files right now
}

// fileMeta is what file.read sends first and last.
type fileMeta struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type filePane struct {
	ID, Host, Path, Name string
	Size                 int64
	Token                string
	Expires              time.Time
}

func (p *filePane) url() string { return FileRoute + p.Token + "/" + url.PathEscape(p.Name) }

// fileStore holds the file panes and their tokens in memory. A node restart ends all of them.
type fileStore struct {
	mu      sync.Mutex
	panes   []*filePane
	tokens  map[string]string // sha256-hex(token) -> pane ID; one live token per pane
	seq     int
	viewers int
	changed chan struct{}
}

func newFileStore() *fileStore {
	return &fileStore{tokens: map[string]string{}, changed: make(chan struct{})}
}

// wake tells every follower something changed. Caller holds mu.
func (m *fileStore) wake() {
	close(m.changed)
	m.changed = make(chan struct{})
}

// mint gives p a fresh token and ends the old one. Caller holds mu.
func (m *fileStore) mint(p *filePane, now time.Time) error {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	if p.Token != "" {
		delete(m.tokens, tokenKey(p.Token))
	}
	p.Token = hex.EncodeToString(b[:])
	p.Expires = now.Add(fileTokenTTL)
	m.tokens[tokenKey(p.Token)] = p.ID
	return nil
}

func (m *fileStore) find(id string) *filePane {
	for _, p := range m.panes {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// open registers or refreshes the pane of (host, path) and returns its copy and the viewer count.
func (m *fileStore) open(host string, meta fileMeta, now time.Time) (filePane, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var p *filePane
	for _, q := range m.panes {
		if q.Host == host && q.Path == meta.Path {
			p = q
		}
	}
	if p == nil {
		m.seq++
		p = &filePane{ID: "f" + strconv.Itoa(m.seq), Host: host, Path: meta.Path}
		m.panes = append(m.panes, p)
		for len(m.panes) > fileMaxPanes {
			delete(m.tokens, tokenKey(m.panes[0].Token))
			m.panes = m.panes[1:]
		}
	}
	p.Name, p.Size = meta.Name, meta.Size
	if err := m.mint(p, now); err != nil {
		return filePane{}, 0, err
	}
	m.wake()
	return *p, m.viewers, nil
}

// lookup finds the pane a live token belongs to.
func (m *fileStore) lookup(tok string, now time.Time) (filePane, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.tokens[tokenKey(tok)]
	if !ok {
		return filePane{}, false
	}
	p := m.find(id)
	if p == nil || !now.Before(p.Expires) {
		return filePane{}, false
	}
	return *p, true
}

// renewDue renews every pane with under fileRenewBelow left.
func (m *fileStore) renewDue(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	for _, p := range m.panes {
		if p.Expires.Sub(now) < fileRenewBelow && m.mint(p, now) == nil {
			changed = true
		}
	}
	if changed {
		m.wake()
	}
}

func (m *fileStore) renew(id string, now time.Time) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.find(id)
	if p == nil || m.mint(p, now) != nil {
		return "", false
	}
	m.wake()
	return p.url(), true
}

func (m *fileStore) close(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, p := range m.panes {
		if p.ID == id {
			delete(m.tokens, tokenKey(p.Token))
			m.panes = append(m.panes[:i:i], m.panes[i+1:]...)
			m.wake()
			return
		}
	}
}

type filePaneView struct {
	ID   string `json:"id"`
	Host string `json:"host"`
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"url"`
}

func (m *fileStore) watch() ([]filePaneView, <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]filePaneView, 0, len(m.panes))
	for _, p := range m.panes {
		out = append(out, filePaneView{p.ID, p.Host, p.Path, p.Name, p.Size, p.url()})
	}
	return out, m.changed
}

func (m *fileStore) follow() func() {
	m.mu.Lock()
	m.viewers++
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		m.viewers--
		m.mu.Unlock()
	}
}

func fileOpenUsage() *protocol.Error {
	return &protocol.Error{Code: protocol.CodeBadParams, Message: `page.open params are {"host": "<node>", "path": "<path>"}`, Hint: "run: op help page open"}
}

// refuseFileOpen admits the operator and the root chief on the node's own socket.
func refuseFileOpen(req serve.Request) error {
	if req.Caller.Role == protocol.RoleWorker || req.Caller.Carrier == protocol.CarrierTailnet {
		return &protocol.Error{Code: protocol.CodeForbidden, Message: "page.open is for the operator or the root chief on this node's own socket",
			Hint: "run it on the machine that serves the page"}
	}
	return nil
}

func (s *Service) fileOpenHandler(ctx context.Context, req serve.Request) (any, error) {
	if err := refuseFileOpen(req); err != nil {
		return nil, err
	}
	var p FileOpenParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, fileOpenUsage()
		}
	}
	if p.Host == "" {
		p.Host = hosts.Local
	}
	if p.Path == "" || strings.ContainsRune(p.Path, 0) {
		return nil, fileOpenUsage()
	}
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	if !running {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node does not serve the page", Hint: startHint}
	}
	ctx, cancel := context.WithTimeout(ctx, fileStatWait)
	defer cancel()
	conn, err := s.source.Dial(ctx, p.Host)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "reach " + p.Host + ": " + err.Error(), Hint: "run: op node ls"}
	}
	defer conn.Close()
	var meta fileMeta
	if err := conn.Call(ctx, "file.read", map[string]any{"path": p.Path, "stat_only": true}, &meta); err != nil {
		return nil, err
	}
	pane, viewers, err := s.files.open(p.Host, meta, s.now())
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "mint the file link: " + err.Error()}
	}
	s.logMsg("info", "page.file.open", "page file open "+p.Host+":"+pane.Name)
	return FileOpenResult{Host: p.Host, Path: pane.Path, Name: pane.Name, Size: pane.Size, Pane: pane.ID, Viewers: viewers}, nil
}

const filesParams = `files params are exactly one of {"follow": true}, {"renew": "<pane>"} or {"close": "<pane>"}`

// filesFrame answers the page-local files frame: follow the panes, renew one link, or close one pane.
func (r *relay) filesFrame(req request) {
	var p map[string]json.RawMessage
	if len(req.Params) == 0 || json.Unmarshal(req.Params, &p) != nil || len(p) != 1 {
		r.fail(req.ID, protocol.CodeBadParams, filesParams, "")
		return
	}
	store := r.svc.files
	if raw, ok := p["follow"]; ok {
		if string(raw) != "true" {
			r.fail(req.ID, protocol.CodeBadParams, filesParams, "")
			return
		}
		r.followFiles(req)
		return
	}
	for _, key := range []string{"renew", "close"} {
		raw, ok := p[key]
		if !ok {
			continue
		}
		var id string
		if json.Unmarshal(raw, &id) != nil || !filePaneID.MatchString(id) {
			r.fail(req.ID, protocol.CodeBadParams, filesParams, "")
			return
		}
		if key == "close" {
			store.close(id)
			r.reply(answer{ID: req.ID, Result: json.RawMessage("{}")})
			return
		}
		url, found := store.renew(id, r.svc.now())
		if !found {
			r.fail(req.ID, protocol.CodeNotFound, "no such file pane", "")
			return
		}
		b, _ := json.Marshal(struct {
			URL string `json:"url"`
		}{url})
		r.reply(answer{ID: req.ID, Result: b})
		return
	}
	r.fail(req.ID, protocol.CodeBadParams, filesParams, "")
}

// followFiles sends the panes at once, then again after every change, until the socket ends.
func (r *relay) followFiles(req request) {
	store := r.svc.files
	defer store.follow()()
	store.renewDue(r.svc.now())
	for {
		panes, changed := store.watch()
		b, _ := json.Marshal(struct {
			Panes []filePaneView `json:"panes"`
		}{panes})
		r.reply(answer{ID: req.ID, Event: b})
		select {
		case <-r.ctx.Done():
			return
		case <-changed:
		}
	}
}

func setFileHeaders(w http.ResponseWriter, ctype string) {
	h := w.Header()
	h.Set("Content-Security-Policy", filePaneCSP)
	if ctype == "application/pdf" {
		h.Set("Content-Security-Policy", filePanePDFCSP)
		h.Set("Content-Disposition", "inline")
	}
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Del("Set-Cookie")
}

func (s *Service) refuseFile(w http.ResponseWriter, reason string, status int, body string) {
	_ = s.opts.Logger.Log(telemetry.Entry{Time: time.Now(), Level: "warn", Msg: "page file refused: " + reason, Op: "page.file.refused", Status: "error", Error: reason, Trace: telemetry.NewTrace()})
	http.Error(w, body, status)
}

// serveFilePane answers GET /files/<token>/<name>, after the page's sign-in check. The token names one pane;
// the content type comes from the file name, so no file can run script in the page's origin.
func (s *Service) serveFilePane(w http.ResponseWriter, r *http.Request) {
	setFileHeaders(w, "")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		s.refuseFile(w, "method", http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tok, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, FileRoute), "/")
	pane, ok := filePane{}, false
	if mockupTokenRe.MatchString(tok) {
		pane, ok = s.files.lookup(tok, s.now())
	}
	if !ok {
		s.refuseFile(w, "token", http.StatusUnauthorized, "this file link has ended; tap Reload in the pane")
		return
	}
	if name != pane.Name {
		s.refuseFile(w, "name", http.StatusNotFound, "not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), fileReadWait)
	defer cancel()
	conn, err := s.source.Dial(ctx, pane.Host)
	if err != nil {
		s.refuseFile(w, "dial", http.StatusBadGateway, "the node is not reachable")
		return
	}
	defer conn.Close()
	st, err := conn.OpenBytes(ctx, "file.read", map[string]any{"path": pane.Path})
	if err != nil {
		s.refuseFile(w, "open", http.StatusBadGateway, "the node is not reachable")
		return
	}
	wrote := false
	for f := range st.Frames() {
		switch f.Type {
		case protocol.TypeControl:
			var meta fileMeta
			if json.Unmarshal(f.Control, &meta) == nil {
				ctype := fileContentType(pane.Name)
				setFileHeaders(w, ctype)
				w.Header().Set("Content-Type", ctype)
				w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
				wrote = true
			}
		case protocol.TypeData:
			if !wrote {
				s.refuseFile(w, "protocol", http.StatusBadGateway, "bad answer from the node")
				return
			}
			if _, err := w.Write(f.Data); err != nil {
				return
			}
		case protocol.TypeError:
			if wrote {
				return // the length no longer matches; the client sees a short body
			}
			s.refuseFile(w, "node: "+f.Error.Code, fileErrorStatus(f.Error), "cannot read the file")
			return
		}
	}
}

func fileErrorStatus(e *protocol.Error) int {
	switch {
	case e == nil:
		return http.StatusBadGateway
	case e.Code == protocol.CodeNotFound:
		return http.StatusNotFound
	case e.Code == protocol.CodeForbidden:
		return http.StatusForbidden
	case e.Code == protocol.CodeFailed && strings.Contains(e.Message, fileCapMessage):
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadGateway
}
