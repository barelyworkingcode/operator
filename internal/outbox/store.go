// Package outbox keeps worker messages for a node that does not answer: one
// file per message under <dir>/pending, and under <dir>/refused the ones the
// peer turned away. It holds message data only, never a credential.
package outbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
)

const (
	MaxMessages = 100
	MaxBytes    = 10 << 20
	MaxAge      = 7 * 24 * time.Hour
)

type Sender struct {
	Role    string `json:"role"`
	Session string `json:"session,omitempty"`
}

type Entry struct {
	ID       string    `json:"id"`
	Host     string    `json:"host"`
	Name     string    `json:"name"`
	Text     string    `json:"text"`
	From     Sender    `json:"from"`
	Trace    string    `json:"trace,omitempty"`
	QueuedAt time.Time `json:"queued_at"`
}

type Refused struct {
	Entry
	RefusedAt time.Time `json:"refused_at"`
	Code      string    `json:"code"` // the peer's protocol code, "pair", or "unreadable"
	Reason    string    `json:"reason"`
}

// FullError says which cap a Put hit. Limit is "100 messages" or "10 MiB".
type FullError struct {
	Messages, Bytes int
	Limit           string
}

func (e *FullError) Error() string {
	if e.Limit == "10 MiB" {
		return fmt.Sprintf("the outbox on this node is full: %.1f of 10 MiB", float64(e.Bytes)/(1<<20))
	}
	return fmt.Sprintf("the outbox on this node is full: %d of %d messages", e.Messages, MaxMessages)
}

// Store reads the disk on every call and caches nothing, so a file planted
// from outside is seen.
type Store struct {
	dir string
	now func() time.Time
	mu  sync.Mutex

	// OnQuarantine, when set, is told the id of each pending file moved to refused/ as
	// unreadable, with the cause. It runs under the store's lock and must not call the Store.
	OnQuarantine func(id string, cause error)
}

var idPattern = regexp.MustCompile(`^o-(\d+)$`)

// Open does no I/O; the folders are made on the first Put.
func Open(dir string, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{dir: dir, now: now}
}

func (s *Store) pendingDir() string { return filepath.Join(s.dir, "pending") }
func (s *Store) refusedDir() string { return filepath.Join(s.dir, "refused") }

// ids lists the message ids in a folder, oldest first. A dot-prefixed name is
// a temp file from atomicfile and is skipped.
func ids(dir string) ([]string, error) {
	des, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	var out []string
	for _, de := range des {
		name := de.Name()
		id, ok := strings.CutSuffix(name, ".json")
		if !ok || strings.HasPrefix(name, ".") || de.IsDir() || !idPattern.MatchString(id) {
			continue
		}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return idLess(out[i], out[j]) })
	return out, nil
}

func idNumber(id string) int {
	m := idPattern.FindStringSubmatch(id)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func idLess(a, b string) bool { return idNumber(a) < idNumber(b) }

func validID(id string) error {
	if !idPattern.MatchString(id) {
		return fmt.Errorf("outbox: bad message id %q", id)
	}
	return nil
}

func (s *Store) ensureDirs() error {
	for _, d := range []string{s.dir, s.pendingDir(), s.refusedDir()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("make %s: %w", d, err)
		}
	}
	return nil
}

// readEntry parses one file; the id always comes from the file name.
func readEntry(path, id string) (Entry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Entry{}, err
	}
	var e Entry
	if err := json.Unmarshal(data, &e); err != nil {
		return Entry{}, err
	}
	if e.Host == "" || e.Name == "" || e.QueuedAt.IsZero() {
		return Entry{}, errors.New("missing host, name or queued_at")
	}
	e.ID = id
	return e, nil
}

func (s *Store) writeRefused(r Refused) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := s.ensureDirs(); err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(s.refusedDir(), r.ID+".json"), data, 0o600)
}

// quarantine moves a pending file that cannot be read into refused/.
func (s *Store) quarantine(id string, cause error) error {
	path := filepath.Join(s.pendingDir(), id+".json")
	var queued time.Time
	if fi, err := os.Stat(path); err == nil {
		queued = fi.ModTime()
	}
	r := Refused{
		Entry:     Entry{ID: id, QueuedAt: queued},
		RefusedAt: s.now(),
		Code:      "unreadable",
		Reason:    "the file could not be read: " + cause.Error(),
	}
	if err := s.writeRefused(r); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	if s.OnQuarantine != nil {
		s.OnQuarantine(id, cause)
	}
	return nil
}

// load reads every pending entry, oldest first, quarantining unreadable files.
func (s *Store) load() ([]Entry, error) {
	list, err := ids(s.pendingDir())
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, id := range list {
		e, err := readEntry(filepath.Join(s.pendingDir(), id+".json"), id)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			if qerr := s.quarantine(id, err); qerr != nil {
				return nil, qerr
			}
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// Put sweeps, checks both caps, assigns the id and QueuedAt, and writes the
// file. The id is one past the highest on disk, pending or refused.
func (s *Store) Put(e Entry) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.sweep(); err != nil {
		return Entry{}, err
	}
	if err := s.ensureDirs(); err != nil {
		return Entry{}, err
	}
	pending, err := ids(s.pendingDir())
	if err != nil {
		return Entry{}, err
	}
	var used int64
	for _, id := range pending {
		if fi, err := os.Stat(filepath.Join(s.pendingDir(), id+".json")); err == nil {
			used += fi.Size()
		}
	}
	if len(pending) >= MaxMessages {
		return Entry{}, &FullError{Messages: len(pending), Bytes: int(used), Limit: "100 messages"}
	}
	refused, err := ids(s.refusedDir())
	if err != nil {
		return Entry{}, err
	}
	high := 0
	for _, list := range [][]string{pending, refused} {
		if n := len(list); n > 0 {
			high = max(high, idNumber(list[n-1]))
		}
	}
	e.ID = fmt.Sprintf("o-%08d", high+1)
	e.QueuedAt = s.now().UTC()
	data, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return Entry{}, err
	}
	if used+int64(len(data)) > MaxBytes {
		return Entry{}, &FullError{Messages: len(pending), Bytes: int(used), Limit: "10 MiB"}
	}
	if err := atomicfile.Write(filepath.Join(s.pendingDir(), e.ID+".json"), data, 0o600); err != nil {
		return Entry{}, err
	}
	return e, nil
}

// Hosts lists the hosts with pending mail, the one with the oldest message first.
func (s *Store) Hosts() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, e := range all {
		if !seen[e.Host] {
			seen[e.Host] = true
			out = append(out, e.Host)
		}
	}
	return out, nil
}

// Pending lists a host's messages, oldest id first. A file that does not parse
// moves to refused/ with Code "unreadable".
func (s *Store) Pending(host string) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, e := range all {
		if e.Host == host {
			out = append(out, e)
		}
	}
	return out, nil
}

// Done deletes a delivered message. A message already gone is not an error.
func (s *Store) Done(id string) error {
	if err := validID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(filepath.Join(s.pendingDir(), id+".json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", id, err)
	}
	return nil
}

// Refuse moves a pending message to refused/ with the peer's answer.
func (s *Store) Refuse(id, code, reason string) error {
	if err := validID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.pendingDir(), id+".json")
	e, err := readEntry(path, id)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("outbox: no pending message %s", id)
	}
	if err != nil {
		return s.quarantine(id, err)
	}
	if err := s.writeRefused(Refused{Entry: e, RefusedAt: s.now().UTC(), Code: code, Reason: reason}); err != nil {
		return err
	}
	return os.Remove(path)
}

// Sweep removes what is older than MaxAge from pending/ and refused/ and
// returns it. A file that does not parse is judged by its modification time.
func (s *Store) Sweep() ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sweep()
}

func (s *Store) sweep() ([]Entry, error) {
	cutoff := s.now().Add(-MaxAge)
	var dropped []Entry
	for _, dir := range []string{s.pendingDir(), s.refusedDir()} {
		list, err := ids(dir)
		if err != nil {
			return dropped, err
		}
		for _, id := range list {
			path := filepath.Join(dir, id+".json")
			e, err := readEntry(path, id)
			if err != nil {
				fi, serr := os.Stat(path)
				if serr != nil {
					continue
				}
				e = Entry{ID: id, QueuedAt: fi.ModTime()}
			}
			if !e.QueuedAt.Before(cutoff) {
				continue
			}
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return dropped, fmt.Errorf("remove %s: %w", path, err)
			}
			dropped = append(dropped, e)
		}
	}
	return dropped, nil
}

type chiefFile struct {
	Node string `json:"node"`
}

// SetChief remembers the node a chief session was last seen on.
func (s *Store) SetChief(node string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDirs(); err != nil {
		return err
	}
	data, err := json.Marshal(chiefFile{Node: node})
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(s.dir, "chief.json"), data, 0o600)
}

func (s *Store) Chief() (node string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(filepath.Join(s.dir, "chief.json"))
	if err != nil {
		return "", false
	}
	var c chiefFile
	if json.Unmarshal(data, &c) != nil || c.Node == "" {
		return "", false
	}
	return c.Node, true
}
