// Package schedule is the one place a lasting timer of the node lives: named jobs that run on an
// interval, can be listed, and can be run on request.
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

const maxErrorBytes = 512

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ErrUnknown is returned for a job name the scheduler does not hold.
var ErrUnknown = errors.New("no such job")

type Job struct {
	Name  string        // ^[a-z][a-z0-9-]{0,31}$, unique on the node
	Every time.Duration // > 0; from one run's start to the next
	Run   func(ctx context.Context) error
}

type Status struct {
	Name       string `json:"name"`
	Every      string `json:"every"`
	Running    bool   `json:"running"`
	LastRun    string `json:"last_run"`
	LastResult string `json:"last_result"`
	LastError  string `json:"last_error,omitempty"`
	NextRun    string `json:"next_run"`
}

type entry struct {
	job  Job
	mu   sync.Mutex // held for the length of a run: a run never overlaps another of the same job
	wake chan struct{}

	smu     sync.Mutex // guards the fields below
	running bool
	last    time.Time
	result  string
	lastErr string
	next    time.Time
}

type Scheduler struct {
	logger telemetry.Logger

	mu      sync.Mutex
	jobs    map[string]*entry
	ctx     context.Context // nil until Watch starts
	started bool
	closed  bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

func New(logger telemetry.Logger) *Scheduler {
	ctx, cancel := context.WithCancel(context.Background())
	return &Scheduler{logger: logger, jobs: map[string]*entry{}, ctx: ctx, cancel: cancel}
}

func (s *Scheduler) Add(j Job) error {
	if !nameRE.MatchString(j.Name) {
		return fmt.Errorf("job name %q is not lower-case letters, digits and dashes, starting with a letter, at most 32 long", j.Name)
	}
	if j.Every <= 0 || j.Run == nil {
		return fmt.Errorf("job %s needs an interval above zero and a run function", j.Name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("job %s: the scheduler is closed", j.Name)
	}
	if _, ok := s.jobs[j.Name]; ok {
		return fmt.Errorf("a job named %s exists", j.Name)
	}
	e := &entry{job: j, wake: make(chan struct{}, 1), next: time.Now()}
	s.jobs[j.Name] = e
	if s.started {
		s.start(e)
	}
	return nil
}

func (s *Scheduler) start(e *entry) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.loop(e)
	}()
}

// Watch starts every job and returns when the scheduler is closed or ctx ends.
func (s *Scheduler) Watch(ctx context.Context) {
	s.mu.Lock()
	if s.started || s.closed {
		s.mu.Unlock()
		return
	}
	s.started = true
	for _, e := range s.jobs {
		s.start(e)
	}
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		s.cancel()
	case <-s.ctx.Done():
	}
}

func (s *Scheduler) Close(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Scheduler) loop(e *entry) {
	for {
		s.execute(s.ctx, e)
		if !s.waitDue(e) {
			return
		}
	}
}

// waitDue blocks until the job's next_run, which a requested run may have moved later than when the wait began.
// It returns false when the scheduler ends; a wake ends the wait at once.
func (s *Scheduler) waitDue(e *entry) bool {
	for {
		e.smu.Lock()
		wait := time.Until(e.next)
		e.smu.Unlock()
		if wait <= 0 {
			return true
		}
		t := time.NewTimer(wait)
		select {
		case <-s.ctx.Done():
			t.Stop()
			return false
		case <-e.wake:
			t.Stop()
			return true
		case <-t.C:
		}
	}
}

// execute runs the job once after any current run, and records it.
func (s *Scheduler) execute(ctx context.Context, e *entry) Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	start := time.Now()
	e.smu.Lock()
	e.running = true
	e.next = start.Add(e.job.Every)
	e.smu.Unlock()
	err := safeRun(ctx, e.job)
	e.smu.Lock()
	e.running = false
	e.last = start
	if err != nil {
		e.result, e.lastErr = "error", truncate(err.Error())
	} else {
		e.result, e.lastErr = "ok", ""
	}
	e.smu.Unlock()
	if err != nil && ctx.Err() == nil {
		msg := "job " + e.job.Name + ": " + err.Error()
		_ = s.logger.Log(telemetry.Entry{Time: time.Now(), Level: "warn", Msg: msg, Op: "job." + e.job.Name,
			Status: "error", Error: err.Error(), Trace: telemetry.NewTrace()})
	}
	return status(e)
}

func safeRun(ctx context.Context, j Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("job panicked: %v", r)
		}
	}()
	return j.Run(ctx)
}

func truncate(msg string) string {
	if len(msg) <= maxErrorBytes {
		return msg
	}
	return strings.ToValidUTF8(msg[:maxErrorBytes], "")
}

func status(e *entry) Status {
	e.smu.Lock()
	defer e.smu.Unlock()
	st := Status{Name: e.job.Name, Every: e.job.Every.String(), Running: e.running, LastResult: e.result,
		LastError: e.lastErr, NextRun: e.next.UTC().Format(time.RFC3339)}
	if !e.last.IsZero() {
		st.LastRun = e.last.UTC().Format(time.RFC3339)
	}
	return st
}

func (s *Scheduler) List() []Status {
	s.mu.Lock()
	entries := make([]*entry, 0, len(s.jobs))
	for _, e := range s.jobs {
		entries = append(entries, e)
	}
	s.mu.Unlock()
	out := make([]Status, 0, len(entries))
	for _, e := range entries {
		out = append(out, status(e))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Scheduler) find(name string) *entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.jobs[name]
}

// Run runs the named job once, after any run in progress, and waits for it. A failed run is in the Status.
// The run ends when the scheduler closes.
func (s *Scheduler) Run(ctx context.Context, name string) (Status, error) {
	s.mu.Lock()
	e, closed := s.jobs[name], s.closed
	if e != nil && !closed {
		s.wg.Add(1)
	}
	s.mu.Unlock()
	if e == nil {
		return Status{}, ErrUnknown
	}
	if closed {
		return Status{}, errors.New("the scheduler is closed")
	}
	defer s.wg.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()
	return s.execute(ctx, e), nil
}

// Wake queues one run of the named job now; it never blocks, and wakes before a run coalesce.
func (s *Scheduler) Wake(name string) {
	if e := s.find(name); e != nil {
		select {
		case e.wake <- struct{}{}:
		default:
		}
	}
}

func (s *Scheduler) Register(srv *serve.Server) {
	srv.Handle("node.jobs", s.handleJobs)
	srv.Handle("node.jobs.run", s.handleRun)
}

func (s *Scheduler) handleJobs(context.Context, serve.Request) (any, error) {
	return struct {
		Jobs []Status `json:"jobs"`
	}{s.List()}, nil
}

func (s *Scheduler) handleRun(ctx context.Context, req serve.Request) (any, error) {
	var p struct {
		Name string `json:"name"`
	}
	dec := json.NewDecoder(strings.NewReader(string(req.Params)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil || p.Name == "" {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `node.jobs.run params are {"name": "sweep"}`, Hint: "run: op node jobs run --help"}
	}
	st, err := s.Run(ctx, p.Name)
	if errors.Is(err, ErrUnknown) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "no job named " + p.Name + " on this node", Hint: "run: op node jobs ls"}
	}
	return st, err
}
