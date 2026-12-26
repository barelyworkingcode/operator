package chiefpin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// Secret is a stored value the chief sends for a name its configuration binds.
type Secret struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Driver is an external driver script the chief sends to a node whose offers reference it.
type Driver struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Body   []byte `json:"body"`
}

// Bundle is the chief's configuration as a pinned node holds it, in memory only. The values stay raw so
// each store package decodes its own part and no import cycle forms. A bundle with an empty Rev is the
// empty copy of a node that has not synced yet.
type Bundle struct {
	Rev         string          `json:"rev"`
	Chief       string          `json:"chief"`
	Tools       json.RawMessage `json:"tools"`
	HostSecrets json.RawMessage `json:"host_secrets"`
	Hosts       json.RawMessage `json:"hosts"`
	Projects    json.RawMessage `json:"projects"`
	// Isolation is the caller's row of the chief's hosts.json: its minimum isolation and engines. Absent: no record.
	Isolation json.RawMessage `json:"isolation,omitempty"`
	Secrets   []Secret        `json:"secrets,omitempty"`
	Drivers   []Driver        `json:"drivers,omitempty"`
	// MCPs are the chief's MCP entries this node runs; MCPGrants names the MCPs each of its projects may use.
	MCPs      json.RawMessage     `json:"mcps,omitempty"`
	MCPGrants map[string][]string `json:"mcp_grants,omitempty"`
	// Waiting is set by config.get on a node that looks for a chief: why it has none yet.
	Waiting string `json:"waiting,omitempty"`
}

const fetchTimeout = 30 * time.Second

var (
	mu     sync.Mutex
	mem    *Bundle
	source func(ctx context.Context) (*Bundle, error)
	// fetched is the one copy a CLI process took from its node.
	fetched  *Bundle
	inflight chan struct{} // closed when the running fetch ends; readers of other goroutines wait on it
)

// Set gives the node process its copy. The node process calls it before it serves, so a pinned node
// that has not synced reads an empty copy and never its old files.
func Set(b *Bundle) {
	mu.Lock()
	if b != nil {
		b = applyOverlays(b)
	}
	mem = b
	mu.Unlock()
	if f := onSet.Load(); f != nil {
		(*f)()
	}
}

var onSet atomic.Pointer[func()]

// SetOnSet gives the node process the call that runs after each Set, outside the lock.
func SetOnSet(f func()) { onSet.Store(&f) }

// InNode is true in the node process, where the copy lives.
func InNode() bool {
	mu.Lock()
	defer mu.Unlock()
	return mem != nil
}

// SetSource tells a CLI process how to fetch the copy from its local node.
func SetSource(f func(ctx context.Context) (*Bundle, error)) {
	mu.Lock()
	defer mu.Unlock()
	source, fetched = f, nil
}

// Current is the chief's configuration for a node that holds a copy, and nil when it holds none.
// A CLI process asks its node once it has a copy and keeps it for the process.
func Current(stateDir string) (*Bundle, error) {
	if _, ok, err := Pinned(stateDir); err != nil || !ok {
		return nil, err
	}
	return snapshot()
}

// snapshot is the copy the node process holds, or what this CLI process's node answers; nil when no
// source is set or the node does not answer. An answer without a rev is not kept.
func snapshot() (*Bundle, error) {
	for {
		mu.Lock()
		if mem != nil {
			defer mu.Unlock()
			return mem, nil
		}
		if fetched != nil {
			defer mu.Unlock()
			return fetched, nil
		}
		if source == nil {
			mu.Unlock()
			return nil, nil
		}
		if wait := inflight; wait != nil {
			// Another goroutine is fetching: wait for its answer, never read an empty copy meanwhile.
			mu.Unlock()
			select {
			case <-wait:
				continue
			case <-time.After(fetchTimeout + time.Second):
				return nil, errors.New("the node did not answer for its chief's configuration")
			}
		}
		inflight = make(chan struct{})
		src, done := source, inflight
		mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		b, err := src(ctx)
		cancel()
		mu.Lock()
		inflight = nil
		close(done)
		if err == nil && b != nil && b.Rev != "" {
			fetched = b
		}
		mu.Unlock()
		return b, err
	}
}

// Looking is true in the node process while waiting for a chief's configuration: why it has none.
func Looking(stateDir string) (why string, ok bool) {
	if IsContainerNode() {
		return "", false
	}
	mu.Lock()
	held, st := mem, status
	mu.Unlock()
	if held == nil || held.Rev != "" || st.State != "waiting" {
		return "", false
	}
	if st.Error != "" {
		return st.Error, true
	}
	return "no answer yet", true
}

// Status is how the pull stands, for node.stats and the gate. The node process keeps it.
type Status struct {
	Node     string    `json:"node"`
	State    string    `json:"state"` // "waiting" until the first copy, then "synced"
	Rev      string    `json:"rev"`
	SyncedAt time.Time `json:"synced_at"`
	Error    string    `json:"error"`
}

var status Status

// SetStatus records the pull's status.
func SetStatus(s Status) {
	mu.Lock()
	defer mu.Unlock()
	status = s
}

// CurrentStatus is the last status the pull recorded.
func CurrentStatus() Status {
	mu.Lock()
	defer mu.Unlock()
	return status
}

// Held is the copy the node process holds, never nil.
func Held() *Bundle {
	mu.Lock()
	defer mu.Unlock()
	if mem == nil {
		return &Bundle{}
	}
	return mem
}

// OverlayFunc edits a copy of the chief's configuration.
type OverlayFunc func(b *Bundle) error

// RecordHash is the hash of the record called name in a pulled list of records, and of its absence when the
// list has none. An overlay uses it to see that the chief changed the record it edited.
func RecordHash(list json.RawMessage, name string) string {
	var recs []json.RawMessage
	if len(list) > 0 && string(list) != "null" {
		_ = json.Unmarshal(list, &recs)
	}
	for _, r := range recs {
		var head struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(r, &head) == nil && head.Name == name {
			sum := sha256.Sum256(r)
			return hex.EncodeToString(sum[:])
		}
	}
	return "absent"
}

type overlay struct {
	hash  func(*Bundle) string // the chief's record this edit is about, hashed
	apply OverlayFunc
	base  string // hash of that record in the pulled copy the edit was made on
}

var (
	overlays []overlay
	pulled   *Bundle // the chief's copy as pulled, without the edits
)

// AddOverlay applies fn to the held copy and keeps it, so each later pull applies it again until the node
// restarts or the chief changes the record that hash names. A nil hash is a removal: it stays until restart. It writes nothing to disk. An error from fn
// changes nothing.
func AddOverlay(hash func(*Bundle) string, fn OverlayFunc) error {
	mu.Lock()
	defer mu.Unlock()
	if mem == nil || pulled == nil {
		return errors.New("the node holds no copy of its chief's configuration")
	}
	next := *mem
	if err := fn(&next); err != nil {
		return err
	}
	mem = &next
	o := overlay{hash: hash, apply: fn}
	if hash != nil {
		o.base = hash(pulled)
	}
	overlays = append(overlays, o)
	return nil
}

// ClearOverlays forgets the owner's edits, as a re-pin to another chief does.
func ClearOverlays() {
	mu.Lock()
	defer mu.Unlock()
	overlays = nil
}

// applyOverlays is Set's: the edits go onto a fresh copy of the chief's, and one whose record the chief has
// since changed is dropped, because the chief wins.
func applyOverlays(b *Bundle) *Bundle {
	pulled = b
	if b.Rev == "" || len(overlays) == 0 {
		return b
	}
	next := *b
	kept := overlays[:0]
	for _, o := range overlays {
		if o.hash != nil && o.hash(b) != o.base {
			continue
		}
		_ = o.apply(&next)
		kept = append(kept, o)
	}
	overlays = kept
	return &next
}
