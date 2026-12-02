package page

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"barelyworkingcode/operator/internal/chiefdir"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const (
	MockupRoute      = "/mockups/"
	MockupFileCap    = 5 << 20
	mockupTokenTTL   = time.Hour
	mockupRenewBelow = 10 * time.Minute
	mockupMaxPanes   = 8
	mockupMaxList    = 200
	mockupTitleRunes = 80
	mockupTitleRead  = 4096
	mockupIndex      = "index.html"
	mockupTitleFile  = "mockup.md"
	mockupOpenHint   = "put index.html in mockups/<slug>/ in the chief folder"
	chiefInitHint    = "run: op chief set"
)

var mockupSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func ValidMockupSlug(s string) bool { return mockupSlug.MatchString(s) }

type MockupRow struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

type MockupListResult struct {
	Mockups []MockupRow `json:"mockups"` // never null; sorted by slug; at most 200
}

type MockupOpenParams struct {
	Slug string `json:"slug"`
}

type MockupOpenResult struct {
	Slug    string `json:"slug"`
	Title   string `json:"title"`
	Pane    string `json:"pane"`    // "m1", "m2", ...
	Viewers int    `json:"viewers"` // pages following mockups right now
}

type mockupPane struct {
	ID, Slug, Title string
	Token           string
	Expires         time.Time
	Opened          time.Time
}

func (p *mockupPane) url() string { return MockupRoute + p.Token + "/" + p.Slug + "/" + mockupIndex }

// mockupStore holds the panes and their tokens in memory. A node restart ends all of them.
type mockupStore struct {
	mu       sync.Mutex
	panes    []*mockupPane
	tokens   map[string]string // sha256-hex(token) -> pane ID; one live token per pane
	seq      int
	viewers  int
	focusID  string
	focusSeq int
	changed  chan struct{}
}

func newMockupStore() *mockupStore {
	return &mockupStore{tokens: map[string]string{}, changed: make(chan struct{})}
}

func tokenKey(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// wake tells every follower something changed. Caller holds mu.
func (m *mockupStore) wake() {
	close(m.changed)
	m.changed = make(chan struct{})
}

// mint gives p a fresh token and ends the old one. Caller holds mu.
func (m *mockupStore) mint(p *mockupPane, now time.Time) error {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	if p.Token != "" {
		delete(m.tokens, tokenKey(p.Token))
	}
	p.Token = hex.EncodeToString(b[:])
	p.Expires = now.Add(mockupTokenTTL)
	m.tokens[tokenKey(p.Token)] = p.ID
	return nil
}

func (m *mockupStore) find(id string) *mockupPane {
	for _, p := range m.panes {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// open registers or refreshes the pane of slug and returns its copy and the viewer count.
func (m *mockupStore) open(slug, title string, now time.Time) (mockupPane, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var p *mockupPane
	for _, q := range m.panes {
		if q.Slug == slug {
			p = q
		}
	}
	if p == nil {
		m.seq++
		p = &mockupPane{ID: "m" + strconv.Itoa(m.seq), Slug: slug, Opened: now}
		m.panes = append(m.panes, p)
		for len(m.panes) > mockupMaxPanes {
			old := m.panes[0]
			delete(m.tokens, tokenKey(old.Token))
			m.panes = m.panes[1:]
		}
	}
	p.Title = title
	if err := m.mint(p, now); err != nil {
		return mockupPane{}, 0, err
	}
	m.wake()
	return *p, m.viewers, nil
}

// lookup finds the pane a live token belongs to.
func (m *mockupStore) lookup(tok string, now time.Time) (mockupPane, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.tokens[tokenKey(tok)]
	if !ok {
		return mockupPane{}, false
	}
	p := m.find(id)
	if p == nil || !now.Before(p.Expires) {
		return mockupPane{}, false
	}
	return *p, true
}

// renewDue renews every pane with under mockupRenewBelow left, so a page that returns after an hour shows a live pane.
func (m *mockupStore) renewDue(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	for _, p := range m.panes {
		if p.Expires.Sub(now) < mockupRenewBelow && m.mint(p, now) == nil {
			changed = true
		}
	}
	if changed {
		m.wake()
	}
}

func (m *mockupStore) renew(id string, now time.Time) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.find(id)
	if p == nil || m.mint(p, now) != nil {
		return "", false
	}
	m.wake()
	return p.url(), true
}

func (m *mockupStore) close(id string) {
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

type mockupPaneView struct {
	ID    string `json:"id"`
	Slug  string `json:"slug"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// watch returns the panes, the last focus request and the channel that closes at the next change.
func (m *mockupStore) watch() ([]mockupPaneView, *focusView, <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]mockupPaneView, 0, len(m.panes))
	for _, p := range m.panes {
		out = append(out, mockupPaneView{p.ID, p.Slug, p.Title, p.url()})
	}
	var f *focusView
	if m.focusSeq > 0 {
		f = &focusView{m.focusID, m.focusSeq}
	}
	return out, f, m.changed
}

func (m *mockupStore) follow() func() {
	m.mu.Lock()
	m.viewers++
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		m.viewers--
		m.mu.Unlock()
	}
}

func (s *Service) now() time.Time { return s.opts.Clock() }

// mockupRoots opens the chief folder and, for a slug, its mockup folder. The caller closes both roots.
func (s *Service) mockupRoots(slug string) (chief, mock *os.Root, err error) {
	dir, ok, err := chiefdir.Recorded(s.opts.StateDir)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, errNoChiefFolder
	}
	chief, err = os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	if slug == "" {
		return chief, nil, nil
	}
	if fi, err := chief.Lstat("mockups/" + slug); err != nil || !fi.IsDir() {
		chief.Close()
		return nil, nil, fs.ErrNotExist
	}
	mock, err = chief.OpenRoot("mockups/" + slug)
	if err != nil {
		chief.Close()
		return nil, nil, err
	}
	return chief, mock, nil
}

var errNoChiefFolder = errors.New("no chief folder is recorded")

func (s *Service) mockupError(err error) error {
	if errors.Is(err, errNoChiefFolder) {
		return &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error(), Hint: chiefInitHint}
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: "read the chief folder: " + err.Error(), Hint: "fix ~/.op/chief.json"}
}

func isPlainFile(r *os.Root, name string) bool {
	fi, err := r.Lstat(name)
	return err == nil && fi.Mode().IsRegular()
}

// mockupTitle reads the first line of mockup.md. Absent, empty or not a plain file gives the slug.
func mockupTitle(mock *os.Root, slug string) string {
	if !isPlainFile(mock, mockupTitleFile) {
		return slug
	}
	f, err := mock.OpenFile(mockupTitleFile, assetFlags, 0)
	if err != nil {
		return slug
	}
	defer f.Close()
	buf := make([]byte, mockupTitleRead)
	n, _ := f.Read(buf)
	line, _, _ := strings.Cut(string(buf[:n]), "\n")
	line = strings.TrimLeft(line, "# ")
	line = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, line)
	if rs := []rune(line); len(rs) > mockupTitleRunes {
		line = string(rs[:mockupTitleRunes])
	}
	if line = strings.TrimSpace(line); line == "" {
		return slug
	}
	return line
}

func (s *Service) mockupListHandler(_ context.Context, req serve.Request) (any, error) {
	if err := s.refuseCaller(req); err != nil {
		return nil, err
	}
	chief, _, err := s.mockupRoots("")
	if err != nil {
		return nil, s.mockupError(err)
	}
	defer chief.Close()
	rows := []MockupRow{}
	dirents, err := fs.ReadDir(chief.FS(), "mockups")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, s.mockupError(err)
	}
	sort.Slice(dirents, func(i, j int) bool { return dirents[i].Name() < dirents[j].Name() })
	for _, d := range dirents {
		if len(rows) >= mockupMaxList {
			break
		}
		slug := d.Name()
		if !d.IsDir() || !ValidMockupSlug(slug) {
			continue
		}
		mock, err := chief.OpenRoot("mockups/" + slug)
		if err != nil {
			continue
		}
		if isPlainFile(mock, mockupIndex) {
			rows = append(rows, MockupRow{Slug: slug, Title: mockupTitle(mock, slug)})
		}
		mock.Close()
	}
	s.logMsg("info", "page.mockup.list", "page mockup list")
	return MockupListResult{Mockups: rows}, nil
}

func (s *Service) mockupOpenHandler(_ context.Context, req serve.Request) (any, error) {
	if err := s.refuseCaller(req); err != nil {
		return nil, err
	}
	var p MockupOpenParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `mockup.open params are {"slug": "<slug>"}`}
		}
	}
	if !ValidMockupSlug(p.Slug) {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "a slug is lower-case letters, digits and hyphens, up to 63, starting with a letter or digit",
			Hint: "run: op help page mockup"}
	}
	chief, mock, err := s.mockupRoots(p.Slug)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "mockup " + p.Slug + " has no index.html", Hint: mockupOpenHint}
	case err != nil:
		return nil, s.mockupError(err)
	}
	defer chief.Close()
	defer mock.Close()
	if !isPlainFile(mock, mockupIndex) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "mockup " + p.Slug + " has no index.html", Hint: mockupOpenHint}
	}
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	if !running {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node does not serve the page", Hint: startHint}
	}
	pane, viewers, err := s.mockups.open(p.Slug, mockupTitle(mock, p.Slug), s.now())
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "mint the mockup link: " + err.Error()}
	}
	s.logMsg("info", "page.mockup.open", "page mockup open "+p.Slug)
	return MockupOpenResult{Slug: pane.Slug, Title: pane.Title, Pane: pane.ID, Viewers: viewers}, nil
}
