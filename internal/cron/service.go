package cron

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/schedule"
	"barelyworkingcode/operator/internal/serve"
)

const FileName = "schedules.json"

const (
	maxRuns       = 20
	noticeTimeout = 10 * time.Second
	// every is how often the cron job looks at the clock: often enough that no minute goes unseen.
	every = 10 * time.Second

	ResultOK     = "ok"
	ResultFailed = "failed"
)

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

type Def struct {
	Name   string `json:"name"`
	Cron   string `json:"cron"`
	TZ     string `json:"tz"` // an IANA zone; "" is the node's own
	Script string `json:"script,omitempty"`

	Prompt  string `json:"prompt,omitempty"`
	Project string `json:"project,omitempty"` // [<node>/]<project>; none sends the prompt to the chief
	Tool    string `json:"tool,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
}

type Schedule struct {
	Def
	Runs []Run `json:"runs"`
}

type Run struct {
	ID        int       `json:"id"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	Result    string    `json:"result"` // ok or failed
	Error     string    `json:"error,omitempty"`
	ExitCode  *int      `json:"exit_code,omitempty"`
	Session   string    `json:"session,omitempty"`
}

// NextID is the id the schedule's next run takes.
func (s Schedule) NextID() int {
	if len(s.Runs) == 0 {
		return 1
	}
	return s.Runs[0].ID + 1
}

type View struct {
	Def
	NextRun string `json:"next_run"`
	Running bool   `json:"running"`
	LastRun *Run   `json:"last_run,omitempty"`
}

// Runner executes a schedule once and says how it went. It sets Result, Error and ExitCode; the Service sets the
// id and the times.
type Runner func(ctx context.Context, s Schedule) Run

// Service stores the schedules, fires them at their cron minute and serves schedule.add|ls|rm|run.
type Service struct {
	path   string
	run    Runner
	notify func(ctx context.Context, s Schedule, r Run) // told of each failed run once it is recorded
	ctx    context.Context
	stop   context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex // guards the file and the maps
	running map[string]bool
	fired   map[string]time.Time // wall minutes already consumed, as name|minute in the schedule's zone, with when
	epoch   map[string]int       // removals of each name, so a run never lands on a schedule added again
	saveErr error                // a run that could not be recorded, for the next tick to report
}

func New(stateDir string, run Runner, notify func(ctx context.Context, s Schedule, r Run)) *Service {
	ctx, stop := context.WithCancel(context.Background())
	return &Service{path: filepath.Join(stateDir, FileName), run: run, notify: notify, ctx: ctx, stop: stop,
		running: map[string]bool{}, fired: map[string]time.Time{}, epoch: map[string]int{}}
}

func (s *Service) Register(srv *serve.Server) {
	srv.Handle("schedule.add", s.handleAdd)
	srv.Handle("schedule.ls", s.handleLs)
	srv.Handle("schedule.rm", s.handleRm)
	srv.Handle("schedule.run", s.handleRun)
}

func (s *Service) Job() schedule.Job {
	return schedule.Job{Name: "cron", Every: every, Run: s.tick}
}

// Quiesce ends the runs in progress and waits for them, so a prompt run's session is stopped while the node still
// answers. Schedules fire again afterwards.
func (s *Service) Quiesce(ctx context.Context) {
	s.mu.Lock()
	s.stop()
	s.ctx, s.stop = context.WithCancel(context.Background())
	s.mu.Unlock()
	_ = s.wait(ctx)
}

func (s *Service) Close(ctx context.Context) error {
	s.mu.Lock()
	s.stop()
	s.mu.Unlock()
	return s.wait(ctx)
}

func (s *Service) wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type file struct {
	Schedules []Schedule `json:"schedules"`
}

func rpcErr(code, hint, format string, a ...any) *protocol.Error {
	return &protocol.Error{Code: code, Message: fmt.Sprintf(format, a...), Hint: hint}
}

// load reads the schedules and finds the named one; with no name it finds none. The caller holds mu.
func (s *Service) load(name string) (all []Schedule, i int, err error) {
	b, err := os.ReadFile(s.path)
	var f file
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, -1, rpcErr(protocol.CodeFailed, "fix ~/.op/"+FileName+", then run the command again", "%s cannot be read: %v", s.path, err)
	}
	return f.Schedules, slices.IndexFunc(f.Schedules, func(sc Schedule) bool { return sc.Name == name }), nil
}

// save writes the schedules. The caller holds mu.
func (s *Service) save(all []Schedule) error {
	if err := atomicfile.WriteJSON(s.path, file{append([]Schedule{}, all...)}, 0o600); err != nil {
		return rpcErr(protocol.CodeFailed, "check the space and the permissions of ~/.op", "%v", err)
	}
	return nil
}

func notFound(name string) *protocol.Error {
	return rpcErr(protocol.CodeNotFound, "run: op schedule ls", "no schedule named %s", name)
}

// find is load of a schedule that must exist.
func (s *Service) find(name string) ([]Schedule, int, error) {
	all, i, err := s.load(name)
	if err == nil && i < 0 {
		err = notFound(name)
	}
	return all, i, err
}

// when reads the cron and the zone of a definition. Only an IANA name is a zone: Go's own "Local" is not.
func (d Def) when() (Spec, *time.Location, error) {
	spec, err := Parse(d.Cron)
	if err != nil {
		return spec, nil, err
	}
	loc := time.Local
	if d.TZ != "" {
		if loc, err = time.LoadLocation(d.TZ); err != nil || d.TZ == "Local" {
			return spec, nil, fmt.Errorf("zone %q is not an IANA zone name, such as Asia/Tokyo", d.TZ)
		}
	}
	return spec, loc, nil
}

// next is the first minute after now that the definition names, in its zone; zero when there is none.
func (d Def) next(now time.Time) (time.Time, error) {
	spec, loc, err := d.when()
	if err != nil {
		return time.Time{}, err
	}
	return spec.Next(now.In(loc)), nil
}

// repeatWindow is how long a fired wall minute stays consumed: longer than any clock rollback.
const repeatWindow = 3 * time.Hour

func (s *Service) tick(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, _, err := s.load("")
	errs := []error{err, s.saveErr}
	s.saveErr = nil
	for k, t := range s.fired {
		if time.Since(t) > repeatWindow {
			delete(s.fired, k)
		}
	}
	for _, sc := range all {
		spec, loc, werr := sc.when()
		if werr != nil {
			errs = append(errs, fmt.Errorf("schedule %s: %w", sc.Name, werr))
			continue
		}
		now := time.Now().In(loc)
		key := sc.Name + "|" + now.Format("2006-01-02 15:04")
		if !spec.Matches(now) || !s.fired[key].IsZero() {
			continue
		}
		s.fired[key] = now
		if !s.running[sc.Name] {
			s.launch(sc)
		}
	}
	return errors.Join(errs...)
}

// launch starts a run of sc in the background and returns the channel that gets the run once it is recorded. The
// caller holds mu and has checked that no run is active.
func (s *Service) launch(sc Schedule) <-chan Run {
	s.running[sc.Name] = true
	epoch, ctx := s.epoch[sc.Name], s.ctx
	done := make(chan Run, 1)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		started := time.Now().UTC()
		run := s.run(ctx, sc)
		run.ID, run.StartedAt, run.EndedAt = sc.NextID(), started, time.Now().UTC()
		s.mu.Lock()
		delete(s.running, sc.Name)
		if err := s.record(sc.Name, epoch, run); err != nil {
			if run.Error != "" {
				run.Error += "; "
			}
			run.Result, run.Error = ResultFailed, run.Error+"record: "+err.Error()
			s.saveErr = fmt.Errorf("schedule %s run %d: %w", sc.Name, run.ID, err)
		}
		s.mu.Unlock()
		if run.Result == ResultFailed && s.notify != nil {
			nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), noticeTimeout)
			s.notify(nctx, sc, run)
			cancel()
		}
		done <- run
	}()
	return done
}

// record puts the run at the head of the schedule's history. A schedule removed during the run, and perhaps added
// again, keeps no record of it; one replaced during the run keeps its history and takes the run.
func (s *Service) record(name string, epoch int, run Run) error {
	all, i, err := s.load(name)
	if err != nil || i < 0 || s.epoch[name] != epoch {
		return err
	}
	all[i].Runs = append([]Run{run}, all[i].Runs...)
	all[i].Runs = all[i].Runs[:min(len(all[i].Runs), maxRuns)]
	return s.save(all)
}

func decode(req serve.Request, method, shape string, p any) error {
	dec := json.NewDecoder(strings.NewReader(string(req.Params)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(p); err != nil {
		return rpcErr(protocol.CodeBadParams, "run: op help "+strings.ReplaceAll(method, ".", " "), "%s params are %s", method, shape)
	}
	return nil
}

// view describes sc as of now. The caller holds mu.
func (s *Service) view(sc Schedule, now time.Time) View {
	v := View{Def: sc.Def, Running: s.running[sc.Name]}
	if len(sc.Runs) > 0 {
		v.LastRun = &sc.Runs[0]
	}
	if next, err := sc.next(now); err == nil && !next.IsZero() {
		v.NextRun = next.Format(time.RFC3339)
	}
	return v
}

// check refuses a definition that cannot run.
func (d Def) check(now time.Time) error {
	next, err := d.next(now)
	switch {
	case !nameRE.MatchString(d.Name):
		err = fmt.Errorf("schedule name %q is not lower-case letters, digits and dashes, starting with a letter, at most 32 long", d.Name)
	case err != nil:
	case next.IsZero():
		err = fmt.Errorf("cron %q names no minute within 5 years", d.Cron)
	case (d.Script == "") == (d.Prompt == ""):
		err = errors.New("pass exactly one of script and prompt")
	case d.Script != "" && d.Project+d.Tool+d.Model+d.Effort != "":
		err = errors.New("a script takes no project, tool, model or effort")
	case d.Tool != "" && d.Project == "":
		err = errors.New("a tool needs a project")
	case d.Prompt != "" && d.Project == "" && d.Model+d.Effort != "":
		err = errors.New("a prompt to the chief takes no model or effort")
	}
	if err != nil {
		return rpcErr(protocol.CodeBadParams, "run: op help schedule add", "%v", err)
	}
	return nil
}

func (s *Service) handleAdd(_ context.Context, req serve.Request) (any, error) {
	var d Def
	if err := decode(req, "schedule.add", `{"name","cron","tz","script","prompt","project","tool","model","effort"}`, &d); err != nil {
		return nil, err
	}
	now := time.Now()
	if err := d.check(now); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, i, err := s.load(d.Name)
	if err != nil {
		return nil, err
	}
	sc := Schedule{Def: d, Runs: []Run{}}
	if i >= 0 {
		sc.Runs = all[i].Runs
		all[i] = sc
	} else {
		all = append(all, sc)
	}
	if err := s.save(all); err != nil {
		return nil, err
	}
	return map[string]View{"schedule": s.view(sc, now)}, nil
}

type nameParams struct {
	Name string `json:"name"`
}

func (s *Service) handleLs(_ context.Context, req serve.Request) (any, error) {
	var p nameParams
	if len(req.Params) > 0 {
		if err := decode(req, "schedule.ls", `{"name"?}`, &p); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, i, err := s.load(p.Name)
	if err == nil && p.Name != "" && i < 0 {
		err = notFound(p.Name)
	}
	if err != nil {
		return nil, err
	}
	res := map[string]any{}
	if p.Name != "" {
		res["runs"], all = append([]Run{}, all[i].Runs...), all[i:i+1]
	}
	views := []View{}
	for _, sc := range all {
		views = append(views, s.view(sc, time.Now()))
	}
	res["schedules"] = views
	return res, nil
}

func (s *Service) handleRm(_ context.Context, req serve.Request) (any, error) {
	var p nameParams
	if err := decode(req, "schedule.rm", `{"name"}`, &p); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, i, err := s.find(p.Name)
	if err == nil {
		if err = s.save(slices.Delete(all, i, i+1)); err == nil {
			s.epoch[p.Name]++
		}
	}
	return p, err
}

// handleRun starts the run and waits for it. The run belongs to the service: a call that ends first stops the
// wait, not the run.
func (s *Service) handleRun(ctx context.Context, req serve.Request) (any, error) {
	var p nameParams
	if err := decode(req, "schedule.run", `{"name"}`, &p); err != nil {
		return nil, err
	}
	s.mu.Lock()
	all, i, err := s.find(p.Name)
	if err == nil && s.running[p.Name] {
		err = rpcErr(protocol.CodeFailed, "run: op schedule ls "+p.Name, "schedule %s is running", p.Name)
	}
	var done <-chan Run
	if err == nil {
		done = s.launch(all[i])
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case run := <-done:
		return run, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
