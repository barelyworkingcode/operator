// Package topic holds the node's topic records.
//
// A topic is a label for a piece of work. It is also the reach between its workers: two workers of one node bound to
// the same open topic may message each other. The node's own binding decides that, never a topic a caller names.
package topic

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/authz"
)

const (
	StatusOpen = "open"
	StatusDone = "done"

	recordFile = "topic.json"
	topicsDir  = "topics"
	maxTitle   = 80
)

// Participant is a session that took part in a topic. Session is "<node>/<name>".
type Participant struct {
	Session string `json:"session"`
	Harness string `json:"harness"`
	Agent   string `json:"agent,omitempty"`
}

// Record is topics/<id>/topic.json.
type Record struct {
	Project        string        `json:"project,omitempty"`
	ProjectDir     string        `json:"project_dir,omitempty"`
	ID             string        `json:"id"`
	Workflow       string        `json:"workflow,omitempty"`
	Issue          int           `json:"issue,omitempty"`
	Title          string        `json:"title"`
	Status         string        `json:"status"`
	WaitingOnOwner bool          `json:"waiting_on_owner"`
	Participants   []Participant `json:"participants"`
	Lead           string        `json:"lead"` // a local PM session name; empty on legacy labels
	LeadTool       string        `json:"lead_tool,omitempty"`
	LeadModel      string        `json:"lead_model,omitempty"`
	LeadEffort     string        `json:"lead_effort,omitempty"`
	CreatedAt      time.Time     `json:"created_at"`
	LastMessageAt  time.Time     `json:"last_message_at,omitzero"`
	ClosedAt       time.Time     `json:"closed_at,omitzero"`
	PendingReap    []string      `json:"pending_reap,omitempty"` // nodes whose containers for this topic are not yet removed; the node retries until they are
	ReopenedAt     time.Time     `json:"reopened_at,omitzero"`   // set by topic.reopen; holds the topic open until closeTopic clears it
	BumpedAt       time.Time     `json:"bumped_at,omitzero"`     // the end of the last lead turn an owner message reached with a reply
}

var ErrNotFound = errors.New("no such topic")

const (
	randomPart = `[0-9a-f]{8}-(?:[0-9a-f]{6}|[0-9a-f]{32})`
	refPart    = `[a-z0-9][a-z0-9-]{0,40}-[1-9][0-9]{0,8}`
)

var idForm = regexp.MustCompile(`^(?:` + randomPart + `|` + refPart + `)$`)

var randomForm = regexp.MustCompile(`^` + randomPart + `$`)

var refForm = regexp.MustCompile(`^([a-z0-9][a-z0-9-]{0,40})#([1-9][0-9]{0,8})$`)

// ValidID is true for the shape of a topic id: a random id (8 hex of the node id, a dash, then 32 random hex, or 6 in
// ids made before the wide form), or an issue id "<project>-<issue>".
func ValidID(id string) bool { return idForm.MatchString(id) }

// RefID is the id of the topic for an issue.
func RefID(project string, issue int) string { return fmt.Sprintf("%s-%d", project, issue) }

// ParseRef turns "<project>#<n>" into "<project>-<n>".
func ParseRef(s string) (string, bool) {
	m := refForm.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	return m[1] + "-" + m[2], true
}

// Short is an issue id as "<project>#<n>"; a random id is returned unchanged.
func Short(id string) string {
	if !ValidID(id) || randomForm.MatchString(id) {
		return id
	}
	i := strings.LastIndex(id, "-")
	return id[:i] + "#" + id[i+1:]
}

// CleanTitle is a title as the record keeps it: one line, at most 80 runes.
func CleanTitle(title string) string {
	title = strings.Join(strings.Fields(title), " ")
	if r := []rune(title); len(r) > maxTitle {
		title = strings.TrimSpace(string(r[:maxTitle]))
	}
	return title
}

// Store is the topic folder of one node. Every Open of one state folder returns the same Store, so its
// one mutex serialises every write.
type Store struct {
	dir    string
	prefix string
	mu     sync.Mutex
}

var (
	storesMu sync.Mutex
	stores   = map[string]*Store{}
)

// Open gives the store of a state folder. The id prefix is the first 8 hex of the node's own id.
func Open(stateDir string) (*Store, error) {
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		abs = stateDir
	}
	storesMu.Lock()
	defer storesMu.Unlock()
	if s, ok := stores[abs]; ok {
		return s, nil
	}
	id, err := authz.NodeID(stateDir)
	if err != nil {
		return nil, fmt.Errorf("open topics: %w", err)
	}
	s := &Store{dir: filepath.Join(stateDir, topicsDir), prefix: id[:8]}
	stores[abs] = s
	return s, nil
}

func (s *Store) path(id string) string { return filepath.Join(s.dir, id, recordFile) }

// New makes an open topic. id "" mints a random id. A non-empty id is used as is; when its folder exists, New
// returns that record with existed true and writes nothing.
func (s *Store) New(title, id string) (rec Record, existed bool, err error) {
	title = CleanTitle(title)
	if title == "" {
		return Record{}, false, errors.New("a topic needs a title")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != "" {
		r, err := s.Get(id)
		if err == nil {
			return r, true, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return Record{}, false, err
		}
	} else {
		for range 8 {
			var raw [16]byte
			if _, err := rand.Read(raw[:]); err != nil {
				return Record{}, false, fmt.Errorf("mint a topic id: %w", err)
			}
			cand := s.prefix + "-" + hex.EncodeToString(raw[:])
			if _, err := os.Stat(filepath.Join(s.dir, cand)); err != nil {
				id = cand
				break
			}
		}
		if id == "" {
			return Record{}, false, errors.New("cannot mint a free topic id")
		}
	}
	r := Record{ID: id, Title: title, Status: StatusOpen, Participants: []Participant{}, CreatedAt: time.Now().UTC()}
	if err := os.MkdirAll(filepath.Join(s.dir, id), 0o700); err != nil {
		return Record{}, false, fmt.Errorf("create topic folder %s: %w", filepath.Join(s.dir, id), err)
	}
	if err := s.write(r); err != nil {
		return Record{}, false, err
	}
	return r, false, nil
}

func (s *Store) write(r Record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode topic %s: %w", r.ID, err)
	}
	return atomicfile.Write(s.path(r.ID), append(b, '\n'), 0o600)
}

// Get is ErrNotFound for an id with no record, and for text that is not an id.
func (s *Store) Get(id string) (Record, error) {
	if !ValidID(id) {
		return Record{}, ErrNotFound
	}
	b, err := os.ReadFile(s.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, fmt.Errorf("read topic %s: %w", id, err)
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return Record{}, fmt.Errorf("decode %s: %w", s.path(id), err)
	}
	if r.Participants == nil {
		r.Participants = []Participant{}
	}
	return r, nil
}

// List is every topic, oldest first. A folder with no topic.json is skipped.
func (s *Store) List() ([]Record, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Record{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", s.dir, err)
	}
	out := []Record{}
	for _, e := range entries {
		if !e.IsDir() || !ValidID(e.Name()) {
			continue
		}
		r, err := s.Get(e.Name())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Update applies fn to the record and writes it: the only write path after New. fn cannot change the id.
func (s *Store) Update(id string, fn func(*Record)) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.Get(id)
	if err != nil {
		return Record{}, err
	}
	fn(&r)
	r.ID = id
	if r.Participants == nil {
		r.Participants = []Participant{}
	}
	if err := s.write(r); err != nil {
		return Record{}, err
	}
	return r, nil
}

// Touch adds p to the participants once and stamps the latest message time. An empty p.Session adds
// nobody; a zero at leaves the time alone.
func (s *Store) Touch(id string, p Participant, at time.Time) error {
	_, err := s.Update(id, func(r *Record) {
		if p.Session != "" {
			known := false
			for i := range r.Participants {
				if r.Participants[i].Session == p.Session {
					known = true
					if r.Participants[i].Harness == "" {
						r.Participants[i].Harness = p.Harness
					}
				}
			}
			if !known {
				r.Participants = append(r.Participants, p)
			}
		}
		if at.After(r.LastMessageAt) {
			r.LastMessageAt = at.UTC()
		}
	})
	return err
}
