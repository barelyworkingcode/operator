package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

// Engine runs the registered commands as jobs. Its table lives in memory: a restart forgets every job.
type Engine struct {
	store  *Store
	root   string // <state>/service/jobs
	log    telemetry.Logger
	runner execRunner
	ttl    time.Duration

	mu           sync.Mutex
	jobs         map[string]*tracked
	queue        []*tracked // queued jobs, oldest first
	running      map[string]int
	runningTotal int
	liveInput    int64
	closing      bool
	wg           sync.WaitGroup
}

// NewEngine empties <state>/service/jobs: a folder there belongs to a run that has ended.
func NewEngine(store *Store, stateDir string, log telemetry.Logger) *Engine {
	e := &Engine{
		store: store, root: filepath.Join(stateDir, "service", "jobs"), log: log, runner: execRunner{},
		ttl: DefaultTTL, jobs: map[string]*tracked{}, running: map[string]int{},
	}
	if n, err := strconv.Atoi(os.Getenv(TTLEnv)); err == nil && n > 0 {
		e.ttl = time.Duration(n) * time.Second
	}
	if err := os.RemoveAll(e.root); err != nil {
		telemetry.LogOp(log, "error", "service.sweep", err)
	}
	return e
}

func (e *Engine) Register(srv *serve.Server) {
	srv.Handle("service.submit", e.submit)
	srv.Handle("service.put", e.put)
	srv.Handle("service.result", e.result)
	srv.Handle("service.cancel", e.cancel)
}

// Close kills the running commands and removes every job folder.
func (e *Engine) Close(ctx context.Context) error {
	e.mu.Lock()
	e.closing = true
	for _, t := range e.jobs {
		switch t.State {
		case StateUploading, StateQueued, StateRunning:
			if t.cancel != nil {
				t.cancel()
			}
			e.finish(t, StateFailed, ReasonNodeStopped, "the node stopped")
		}
	}
	for _, t := range e.jobs {
		for i := range t.timers {
			t.stopTimer(i)
		}
	}
	e.queue = nil
	e.mu.Unlock()

	drained := make(chan struct{})
	go func() { e.wg.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-ctx.Done():
	}
	return os.RemoveAll(e.root)
}

func decode(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return badParams("params do not parse: %v", err)
	}
	return nil
}

func failed(msg string) error { return &protocol.Error{Code: protocol.CodeFailed, Message: msg} }

func notFound(what string) error {
	return &protocol.Error{Code: protocol.CodeNotFound, Message: what + " not found"}
}

func newJobID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("job id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

func (e *Engine) submit(_ context.Context, req serve.Request) (any, error) {
	var p SubmitParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if err := e.store.checkWorker(req.Caller, p); err != nil {
		return nil, err
	}
	entry, ok, err := e.store.Find(p.Interface)
	if err != nil {
		telemetry.LogOp(e.log, "error", "service.submit", err)
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "~/.op/services.json cannot be read", Hint: "fix ~/.op/services.json"}
	}
	if !ok {
		return nil, notFound("service " + strconv.Quote(p.Interface))
	}
	if len(entry.Cmd) == 0 || len(entry.Out) == 0 {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "service " + strconv.Quote(p.Interface) + " has no cmd or no out type", Hint: "fix ~/.op/services.json"}
	}
	outType := p.Out
	if outType == "" {
		outType = entry.Out[0]
	}
	switch {
	case !slices.Contains(entry.In, p.Type):
		return nil, badParams("type %q is not one of the service's inputs: %v", p.Type, entry.In)
	case !slices.Contains(entry.Out, outType):
		return nil, badParams("out %q is not one of the service's outputs: %v", outType, entry.Out)
	case p.Size < 1:
		return nil, badParams("size must be at least 1")
	case p.Size > entry.Limits.MaxInputBytes:
		return nil, badParams("size %d is over the service's limit of %d bytes", p.Size, entry.Limits.MaxInputBytes)
	case len(p.Data) > ChunkBytes:
		return nil, badParams("data is over %d bytes; send the rest with service.put", ChunkBytes)
	case int64(len(p.Data)) > p.Size:
		return nil, badParams("data is longer than size")
	}
	params, err := validateParams(p.Params)
	if err != nil {
		return nil, err
	}
	id, err := newJobID()
	if err != nil {
		return nil, failed(err.Error())
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.closing:
		return nil, failed("the node is stopping")
	case e.pending(entry.Interface) >= QueueLimit:
		return nil, failed("queue full")
	case e.liveInput+p.Size > LiveInputCap:
		return nil, failed("job store full")
	}
	trace := req.Trace
	if trace == "" {
		trace = telemetry.NewTrace()
	}
	t := &tracked{
		Job: Job{
			ID: id, Owner: ownerKey(req.Caller), Interface: entry.Interface, InType: p.Type, OutType: outType,
			Dir: filepath.Join(e.root, id), Trace: trace, Entry: entry, Size: p.Size, State: StateUploading,
			ExitCode: -1, Created: time.Now(),
		},
		changed: make(chan struct{}), exited: make(chan struct{}),
	}
	if err := e.lay(t.Job, params); err != nil {
		_ = os.RemoveAll(t.Dir)
		telemetry.LogOp(e.log, "error", "service.submit", err)
		return nil, failed("the node cannot store the job")
	}
	e.jobs[id] = t
	e.liveInput += t.Size
	t.inputLive = true
	if len(p.Data) > 0 {
		if err := e.store1(t, 0, p.Data); err != nil {
			e.drop(t)
			return nil, err
		}
	}
	e.advance(t)
	return SubmitResult{Job: id, State: t.State, Received: t.Received}, nil
}

// lay creates the job's folders and its read-only params file.
func (e *Engine) lay(j Job, params []byte) error {
	if err := os.MkdirAll(e.root, 0o700); err != nil {
		return err
	}
	for _, d := range []string{j.Dir, filepath.Join(j.Dir, "in"), filepath.Join(j.Dir, "out"), j.workDir(), j.tmpDir()} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return err
		}
	}
	return os.WriteFile(j.paramsPath(), params, 0o400)
}

// pending counts the jobs of an interface that wait for a slot or for their input.
func (e *Engine) pending(iface string) int {
	n := 0
	for _, t := range e.jobs {
		if t.Interface == iface && (t.State == StateUploading || t.State == StateQueued) {
			n++
		}
	}
	return n
}

// store1 writes a chunk of input at offset and counts it. Called with the lock held.
func (e *Engine) store1(t *tracked, offset int64, data []byte) error {
	f, err := os.OpenFile(t.inputPath(), os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.WriteAt(data, offset)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		telemetry.LogOp(e.log, "error", "service.put", err)
		return failed("the node cannot store the upload")
	}
	t.Received += int64(len(data))
	return nil
}

// advance queues a job whose input is complete, else arms the upload timer.
func (e *Engine) advance(t *tracked) {
	if t.Received < t.Size {
		t.setTimer(timerUpload, UploadTimeout, func() { e.uploadTimedOut(t) })
		return
	}
	t.stopTimer(timerUpload)
	t.State = StateQueued
	e.queue = append(e.queue, t)
	e.wake(t)
	e.schedule()
}

func (e *Engine) uploadTimedOut(t *tracked) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t.State != StateUploading {
		return
	}
	e.dropInput(t)
	e.finish(t, StateFailed, ReasonUploadTimeout, "the upload stopped before the last byte")
}

func (e *Engine) wake(t *tracked) {
	close(t.changed)
	t.changed = make(chan struct{})
}

// schedule starts queued jobs while the service and the node have a free slot.
func (e *Engine) schedule() {
	if e.closing {
		return
	}
	for i := 0; i < len(e.queue) && e.runningTotal < NodeCap; {
		t := e.queue[i]
		if e.running[t.Interface] >= t.Entry.Limits.Concurrency {
			i++
			continue
		}
		e.queue = slices.Delete(e.queue, i, i+1)
		e.start(t)
	}
}

func (e *Engine) start(t *tracked) {
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	t.State = StateRunning
	e.running[t.Interface]++
	e.runningTotal++
	e.wake(t)
	e.wg.Add(1)
	go e.run(ctx, t)
}

func (e *Engine) run(ctx context.Context, t *tracked) {
	defer e.wg.Done()
	spec := RunSpec{
		Argv: t.Entry.Cmd, Dir: t.workDir(), Env: buildEnv(t.Job, t.Entry, t.OutType),
		Limits: t.Entry.Limits,
	}
	res := e.runner.Run(ctx, spec)

	e.mu.Lock()
	defer e.mu.Unlock()
	close(t.exited)
	e.running[t.Interface]--
	e.runningTotal--
	e.dropInput(t)
	if t.State == StateRunning { // cancel and Close have ended the job already
		e.conclude(t, res)
	}
	e.schedule()
}

// conclude turns how a command ended into the job's final state.
func (e *Engine) conclude(t *tracked, res RunResult) {
	t.ExitCode = res.ExitCode
	switch {
	case res.StartErr != nil:
		e.finish(t, StateFailed, ReasonStart, "the command could not start")
	case res.TimedOut:
		e.finish(t, StateFailed, ReasonTimeout, fmt.Sprintf("the command ran past %d seconds", t.Entry.Limits.TimeoutS))
	case res.Signal != "":
		e.finish(t, StateFailed, ReasonSignal, "the command was ended by signal "+res.Signal)
	case res.ExitCode != 0:
		msg := failureMessage(res.Stderr)
		if msg == "" {
			msg = fmt.Sprintf("the command exited with code %d", res.ExitCode)
		}
		e.finish(t, StateFailed, ReasonExit, msg)
	default:
		e.checkOutput(t)
	}
}

// checkOutput reads the output through a root on the job folder: a link is refused and a path
// cannot leave the folder.
func (e *Engine) checkOutput(t *tracked) {
	root, err := os.OpenRoot(t.Dir)
	if err != nil {
		e.finish(t, StateFailed, ReasonNoOutput, "the command wrote no output")
		return
	}
	defer root.Close()
	fi, err := root.Lstat(t.outputName())
	switch {
	case err != nil || !fi.Mode().IsRegular():
		e.finish(t, StateFailed, ReasonNoOutput, "the command wrote no output")
	case fi.Size() > t.Entry.Limits.MaxOutputBytes:
		e.finish(t, StateFailed, ReasonOutputTooLarge, fmt.Sprintf("the output is over the limit of %d bytes", t.Entry.Limits.MaxOutputBytes))
	default:
		t.OutSize = fi.Size()
		e.finish(t, StateDone, "", "")
	}
}

// dropInput deletes the input file and gives its bytes back to the store.
func (e *Engine) dropInput(t *tracked) {
	if !t.inputLive {
		return
	}
	t.inputLive = false
	e.liveInput -= t.Size
	_ = os.Remove(t.inputPath())
}

// finish puts the job in a final state, logs it once, and arms its expiry.
func (e *Engine) finish(t *tracked, state, reason, msg string) {
	t.State, t.Reason, t.Message, t.Ended = state, reason, msg, time.Now()
	t.stopTimer(timerUpload)
	e.dropInput(t)
	e.wake(t)
	e.logJob(t)
	t.setTimer(timerExpiry, e.ttl, func() { e.expire(t) })
	e.trimEnded()
}

// logJob writes the one service.job line: ids, states, counts and times, never content, stderr or a path.
func (e *Engine) logJob(t *tracked) {
	status := "ok"
	if t.State != StateDone {
		status = "error"
	}
	d := t.Ended.Sub(t.Created)
	_ = e.log.Log(telemetry.Entry{
		Time: t.Ended, Level: "info", Op: "service.job", Status: status, DurationMS: d.Milliseconds(), Trace: t.Trace,
		Msg: fmt.Sprintf("service.job job=%s interface=%s state=%s reason=%s exit=%d in=%d out=%d",
			t.ID, t.Interface, t.State, t.Reason, t.ExitCode, t.Received, t.OutSize),
	})
}

// trimEnded expires the oldest ended jobs past the retention cap.
func (e *Engine) trimEnded() {
	var ended []*tracked
	for _, t := range e.jobs {
		if t.State == StateDone || t.State == StateFailed {
			ended = append(ended, t)
		}
	}
	if len(ended) <= KeepEnded {
		return
	}
	slices.SortFunc(ended, func(a, b *tracked) int { return a.Ended.Compare(b.Ended) })
	for _, t := range ended[:len(ended)-KeepEnded] {
		e.expireNow(t)
	}
}

func (e *Engine) expire(t *tracked) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t.State == StateDone || t.State == StateFailed {
		e.expireNow(t)
	}
}

// expireNow removes the files and leaves a tombstone that answers expired.
func (e *Engine) expireNow(t *tracked) {
	t.State, t.Reason, t.Message = StateExpired, "", ""
	t.stopTimer(timerExpiry)
	_ = os.RemoveAll(t.Dir)
	e.wake(t)
	t.setTimer(timerTombstone, TombstoneFor, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.jobs[t.ID] == t {
			delete(e.jobs, t.ID)
		}
	})
}

// drop forgets a job and its files. Called with the lock held, for a job no command is using.
func (e *Engine) drop(t *tracked) {
	e.dropInput(t)
	for i := range t.timers {
		t.stopTimer(i)
	}
	delete(e.jobs, t.ID)
	e.queue = slices.DeleteFunc(e.queue, func(q *tracked) bool { return q == t })
	_ = os.RemoveAll(t.Dir)
}

// lookup finds a job of this caller; every other caller's job is not found.
func (e *Engine) lookup(c protocol.Caller, id string) (*tracked, error) {
	id, err := parseJobID(id)
	if err != nil {
		return nil, err
	}
	t, ok := e.jobs[id]
	if !ok || t.Owner != ownerKey(c) {
		return nil, notFound("job")
	}
	return t, nil
}

func (e *Engine) put(_ context.Context, req serve.Request) (any, error) {
	var p PutParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if _, err := parseJobID(p.Job); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	t, err := e.lookup(req.Caller, p.Job)
	if err != nil {
		return nil, err
	}
	switch {
	case t.State != StateUploading:
		return nil, badParams("job is %s, not uploading", t.State)
	case p.Offset != t.Received:
		return nil, badParams("offset %d must equal received %d", p.Offset, t.Received)
	case len(p.Data) == 0 || len(p.Data) > ChunkBytes:
		return nil, badParams("a chunk is 1 to %d bytes", ChunkBytes)
	case t.Received+int64(len(p.Data)) > t.Size:
		return nil, badParams("data goes past size %d", t.Size)
	}
	if err := e.store1(t, p.Offset, p.Data); err != nil {
		return nil, err
	}
	e.advance(t)
	return PutResult{State: t.State, Received: t.Received}, nil
}

func (e *Engine) result(ctx context.Context, req serve.Request) (any, error) {
	var p ResultParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if _, err := parseJobID(p.Job); err != nil {
		return nil, err
	}
	switch {
	case p.WaitS < 0 || p.WaitS > MaxWaitS:
		return nil, badParams("wait_s must be 0 to %d", MaxWaitS)
	case p.After != "" && !allStates[p.After]:
		return nil, badParams("after %q is not a state", p.After)
	case p.Offset < 0:
		return nil, badParams("offset must not be negative")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	t, err := e.lookup(req.Caller, p.Job)
	if err != nil {
		return nil, err
	}
	if p.WaitS > 0 {
		timer := time.NewTimer(time.Duration(p.WaitS) * time.Second)
		defer timer.Stop()
		for !satisfied(t.State, p.After) {
			changed := t.changed
			e.mu.Unlock()
			var stop error
			select {
			case <-changed:
			case <-timer.C:
				stop = errPollEnded
			case <-ctx.Done():
				stop = ctx.Err()
			}
			e.mu.Lock()
			if stop == errPollEnded {
				break
			}
			if stop != nil {
				return nil, stop
			}
		}
	}
	return e.answer(t, p.Offset)
}

// RunText runs a service of this node on text and waits for its answer. The job ends when ctx does. The error holds the
// job's reason and not its message, which can quote the input.
func (e *Engine) RunText(ctx context.Context, iface, text string) (string, error) {
	call := func(params any) serve.Request {
		b, _ := json.Marshal(params)
		return serve.Request{Params: b, Caller: protocol.Caller{Role: protocol.RoleChief, Internal: true}}
	}
	res, err := e.submit(ctx, call(SubmitParams{Interface: iface, Type: "text/plain", Out: "text/plain", Size: int64(len(text)), Data: []byte(text)}))
	if err != nil {
		return "", err
	}
	id := res.(SubmitResult).Job
	defer func() { _, _ = e.cancel(context.WithoutCancel(ctx), call(CancelParams{Job: id})) }()
	for {
		res, err := e.result(ctx, call(ResultParams{Job: id, WaitS: MaxWaitS}))
		if err != nil {
			return "", err
		}
		switch a := res.(ResultAnswer); {
		case a.State == StateDone:
			return string(a.Data), nil
		case terminal(a.State):
			return "", fmt.Errorf("service %s: the job failed: %s", iface, a.Reason)
		}
	}
}

var errPollEnded = fmt.Errorf("poll ended")

// satisfied: with no state named, a poll waits for an end; with one, for any change from it.
func satisfied(state, after string) bool {
	if after != "" {
		return state != after
	}
	return terminal(state)
}

func (e *Engine) answer(t *tracked, offset int64) (any, error) {
	a := ResultAnswer{Job: t.ID, Interface: t.Interface, State: t.State, Reason: t.Reason, Message: t.Message, Offset: offset}
	if t.State != StateDone || e.jobs[t.ID] != t {
		return a, nil
	}
	a.Type, a.Size = t.OutType, t.OutSize
	if offset > t.OutSize {
		return nil, badParams("offset %d is past the result's size %d", offset, t.OutSize)
	}
	n := min(int64(ChunkBytes), t.OutSize-offset)
	data, err := readOutput(t.Job, offset, n)
	if err != nil {
		telemetry.LogOp(e.log, "error", "service.result", err)
		return nil, failed("the result cannot be read")
	}
	a.Data = data
	a.EOF = offset+int64(len(data)) >= t.OutSize
	return a, nil
}

func readOutput(j Job, offset, n int64) ([]byte, error) {
	root, err := os.OpenRoot(j.Dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(j.outputName())
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	got, err := f.ReadAt(buf, offset)
	if err != nil && got == 0 && n > 0 {
		return nil, err
	}
	return buf[:got], nil
}

func (e *Engine) cancel(ctx context.Context, req serve.Request) (any, error) {
	var p CancelParams
	if err := decode(req.Params, &p); err != nil {
		return nil, err
	}
	if _, err := parseJobID(p.Job); err != nil {
		return nil, err
	}
	e.mu.Lock()
	t, err := e.lookup(req.Caller, p.Job)
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}
	wasRunning := t.State == StateRunning
	if wasRunning || t.State == StateUploading || t.State == StateQueued {
		if wasRunning {
			t.cancel()
		}
		e.finish(t, StateFailed, ReasonCancelled, "cancelled")
	}
	e.drop(t)
	e.mu.Unlock()
	if wasRunning {
		// The command is dead when its run returns; only then can the folder go for good.
		select {
		case <-t.exited:
		case <-ctx.Done():
		}
		_ = os.RemoveAll(t.Dir)
	}
	return CancelResult{State: StateFailed, Reason: ReasonCancelled}, nil
}
