package session

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/term"
)

const (
	reasonJoin    = "join"
	reasonDrop    = "drop"
	reasonTake    = "take"
	reasonRelease = "release"

	// viewerQueue caps reads in flight; viewerBytes bounds the memory a stalled viewer holds.
	viewerQueue = 4096
	viewerBytes = 8 << 20
	// The tool gives no signal that it has seen the narrower size, so the nudge waits this long before it restores the size.
	nudgePause = 100 * time.Millisecond
)

// Viewer is one caller's attach to a terminal. out carries the pty's output; it is closed when the pty ends.
// dropped is closed when the queue filled and the viewer was removed.
//
// Kinds, by follow/sized/input:
//   - interactive (Join): follow false, sized false, input always on (SetInput ignores it); counts in the size rule.
//   - follower (JoinFollower): follow true, input off, unsized; does not count in the size rule.
//   - SizeFollower makes it sized and counted; SetInput turns its typing on or off. sized and input are independent: all four combinations are reachable.
//   - A viewer is dropped when its queue fills (fanOut) or it leaves; it is then gone from the set.
//
// A resize of an unsized follower is stored in size and ignored until SizeFollower.
type Viewer struct {
	// Replay is the ring as it stood at the join, oldest chunk first; nil without a ring. Live output follows it with no gap.
	Replay  [][]byte
	size    term.Size
	trace   string
	out     chan []byte
	queued  atomic.Int64 // bytes in out not yet taken
	dropped chan struct{}

	// A follower sets the pty size only while sized, and types only while input is on; an interactive viewer is always on.
	follow bool
	sized  bool // a follower whose size counts: after its first resize, until its unsize
	input  atomic.Bool
	// sizes holds the latest size a follower has not been told yet: one slot, so a slow follower never queues them.
	sizes    chan term.Size
	told     term.Size // the size the follower has been given, at its join or in a notice
	joinSize term.Size // the pty size at the follower's join
}

// Viewers is the set of callers that see one terminal. One reader copies the pty to each viewer's queue.
// The pty is as small as the smallest counted viewer (interactive, or a follower after its resize) in each dimension. The set lives in memory: it ends with the terminal.
type Viewers struct {
	pty    *term.Pty
	rec    *Record
	logger telemetry.Logger

	mu         sync.Mutex
	set        map[*Viewer]struct{}
	size       term.Size
	leftAt     time.Time
	started    bool
	ended      bool
	wobbling   bool        // the nudge's narrow size is not announced to followers
	wobbleBase term.Size   // the size the nudge restores
	typed      atomic.Bool // a viewer sent a carriage return (submitted a line)

	ringMax   int      // bytes the ring may hold; 0 for none
	ring      [][]byte // the newest chunks the pty gave, whole, oldest first
	ringBytes int

	drained  chan struct{} // the reader has ended
	exitOnce sync.Once
	exitRes  any
	exitErr  error
}

// Typed is true once a viewer sent a carriage return; a terminal's own replies do not count.
func (vs *Viewers) Typed() bool { return vs.typed.Load() }

func newViewers(pty *term.Pty, size term.Size, rec *Record, logger telemetry.Logger, ring int) *Viewers {
	return &Viewers{
		pty: pty, rec: rec, logger: logger, set: map[*Viewer]struct{}{}, size: size,
		leftAt: time.Now().UTC(), drained: make(chan struct{}), ringMax: ring,
	}
}

// begin starts the reader of a terminal that keeps a ring, so a tool with no viewer never blocks on a full pty.
func (s *Viewers) begin() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ringMax > 0 && !s.started {
		s.started = true
		go s.read()
	}
}

// Tail is a copy of the ring: the newest output, oldest first. It is empty for a terminal with no ring, or one whose tool has ended.
func (s *Viewers) Tail() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]byte, 0, s.ringBytes)
	for _, c := range s.ring {
		out = append(out, c...)
	}
	return out
}

func (s *Viewers) keepLocked(chunk []byte) {
	s.rec.announce(changeStatus) // the screen grew; ps reads its last line
	if s.ringMax <= 0 {
		return
	}
	s.ring = append(s.ring, chunk)
	s.ringBytes += len(chunk)
	drop := 0
	for s.ringBytes > s.ringMax && drop < len(s.ring)-1 {
		s.ringBytes -= len(s.ring[drop])
		s.ring[drop] = nil
		drop++
	}
	s.ring = s.ring[drop:]
}

func (s *Viewers) addViewerLocked(v *Viewer) {
	v.out = make(chan []byte, viewerQueue)
	v.dropped = make(chan struct{})
	s.set[v] = struct{}{}
	v.Replay = slices.Clone(s.ring)
	if !s.started {
		s.started = true
		go s.read()
	}
}

// Join adds a viewer of the given size, or reports false when the pty has ended. The first join starts the reader.
// With nudge, the tool redraws: the size change is the redraw, or a one-column wobble when the size would not change.
func (s *Viewers) Join(size term.Size, trace string, nudge bool) (*Viewer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return nil, false
	}
	v := &Viewer{size: size, trace: trace}
	v.input.Store(true)
	s.addViewerLocked(v)
	before := s.size
	s.fitLocked()
	if nudge && s.size == before {
		go s.wobble()
	}
	s.note(reasonJoin, trace)
	return v, true
}

// JoinFollower adds a viewer that does not set the size until SizeFollower, and has its input off. It learns the pty size at the join and each change after.
// The tool redraws for it only when no viewer that counts is attached, so a follower never reflows the screen of an owner at a terminal
// or of another page tab.
func (s *Viewers) JoinFollower(trace string) (*Viewer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return nil, false
	}
	size := s.size
	if s.wobbling {
		size = s.wobbleBase // the nudge's narrow size is not the pty's size
	}
	v := &Viewer{trace: trace, follow: true, sizes: make(chan term.Size, 1), told: size, joinSize: size}
	s.addViewerLocked(v)
	if s.attendedLocked() == 0 {
		go s.wobble()
	}
	s.note(reasonJoin, trace)
	return v, true
}

// SizeFollower makes a follower count in the size rule at size, whether or not it has taken input.
func (s *Viewers) SizeFollower(v *Viewer, size term.Size) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, in := s.set[v]; in && v.follow {
		v.size, v.sized = size, true
		s.fitLocked()
	}
}

// UnsizeFollower takes a follower out of the size rule.
func (s *Viewers) UnsizeFollower(v *Viewer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, in := s.set[v]; in && v.follow && v.sized {
		v.sized = false
		s.fitLocked()
	}
}

// SetInput turns a follower's input on or off and writes the viewer event.
func (s *Viewers) SetInput(v *Viewer, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, in := s.set[v]; !in || !v.follow {
		return
	}
	v.input.Store(on)
	reason := reasonRelease
	if on {
		reason = reasonTake
	}
	s.note(reason, v.trace)
}

// attendedLocked counts the viewers that size the pty: interactive viewers and sized followers.
func (s *Viewers) attendedLocked() int {
	n := 0
	for v := range s.set {
		if !v.follow || v.sized {
			n++
		}
	}
	return n
}

// Leave removes v and reports the viewers left. It does nothing for a viewer that is already gone.
func (s *Viewers) Leave(v *Viewer, reason string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, in := s.set[v]; in {
		s.removeLocked(v, reason)
	}
	return len(s.set)
}

func (s *Viewers) Resize(v *Viewer, size term.Size) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, in := s.set[v]; in {
		v.size = size
		s.fitLocked()
	}
}

func (s *Viewers) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.set)
}

func (s *Viewers) Size() term.Size {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.size
}

func (s *Viewers) LeftAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.set) > 0 {
		return time.Time{}
	}
	return s.leftAt
}

// Drained is closed once the reader has the last byte of the pty.
func (s *Viewers) Drained() <-chan struct{} { return s.drained }

// ExitSwitch runs fn once, for every viewer and the exit watcher; each gets the same answer.
func (s *Viewers) ExitSwitch(fn func() (any, error)) (any, error) {
	s.exitOnce.Do(func() { s.exitRes, s.exitErr = fn() })
	return s.exitRes, s.exitErr
}

func (s *Viewers) removeLocked(v *Viewer, reason string) {
	delete(s.set, v)
	if len(s.set) == 0 {
		s.leftAt = time.Now().UTC()
	}
	s.fitLocked()
	s.note(reason, v.trace)
}

// fitLocked sets the pty to the smallest counted viewer; with none, the size stays.
func (s *Viewers) fitLocked() {
	if size, ok := s.smallestLocked(); ok {
		s.resizeLocked(size)
	}
}

func (s *Viewers) smallestLocked() (term.Size, bool) {
	first := true
	var min term.Size
	for v := range s.set {
		if v.follow && !v.sized {
			continue
		}
		if first || v.size.Cols < min.Cols {
			min.Cols = v.size.Cols
		}
		if first || v.size.Rows < min.Rows {
			min.Rows = v.size.Rows
		}
		first = false
	}
	return min, !first
}

func (s *Viewers) resizeLocked(size term.Size) {
	if size != s.size {
		s.size = size
		_ = s.pty.Resize(size)
	}
	s.announceLocked()
}

// announceLocked gives each follower the latest size it has not seen, replacing one it never read.
func (s *Viewers) announceLocked() {
	if s.wobbling {
		return
	}
	for v := range s.set {
		if !v.follow || v.told == s.size {
			continue
		}
		v.told = s.size
		select {
		case <-v.sizes:
		default:
		}
		v.sizes <- s.size
	}
}

// wobble makes the tool redraw: one column narrower, then back. A nudge already running does the same for a later joiner.
func (s *Viewers) wobble() {
	s.mu.Lock()
	if s.wobbling {
		s.mu.Unlock()
		return
	}
	size := s.size
	narrow := size
	if narrow.Cols > 1 {
		narrow.Cols--
	} else {
		narrow.Cols++
	}
	s.wobbling, s.wobbleBase = true, size
	s.resizeLocked(narrow)
	s.mu.Unlock()
	time.Sleep(nudgePause)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wobbling = false
	if sm, ok := s.smallestLocked(); ok {
		size = sm
	}
	s.resizeLocked(size)
}

func (s *Viewers) read() {
	defer close(s.drained)
	buf := make([]byte, readChunk)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			s.fanOut(append([]byte(nil), buf[:n]...))
		}
		if err != nil {
			break
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = true
	s.ring, s.ringBytes = nil, 0
	for v := range s.set {
		close(v.out)
	}
}

// fanOut never waits: a viewer with 8 MiB unread, or a full queue, is removed, so the tool is never held up by a slow one.
func (s *Viewers) fanOut(chunk []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keepLocked(chunk)
	for v := range s.set {
		if v.queued.Load()+int64(len(chunk)) > viewerBytes {
			close(v.dropped)
			s.removeLocked(v, reasonDrop)
			continue
		}
		select {
		case v.out <- chunk:
			v.queued.Add(int64(len(chunk)))
		default:
			close(v.dropped)
			s.removeLocked(v, reasonDrop)
		}
	}
}

func (s *Viewers) note(reason, trace string) {
	n := len(s.set)
	err := s.rec.Update(Event{Kind: EventViewer, Reason: reason, Viewers: &n, Trace: trace}, nil)
	if trace == "" {
		trace = telemetry.NewTrace()
	}
	e := telemetry.Entry{Time: time.Now(), Level: "info", Op: "session.viewer", Status: "ok", Trace: trace, Session: s.rec.Name(),
		Msg: fmt.Sprintf("session %s viewer %s, %d attached", s.rec.Name(), reason, n)}
	if err != nil {
		e.Level, e.Status, e.Error = "error", "error", err.Error()
	}
	_ = s.logger.Log(e)
}
