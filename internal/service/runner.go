package service

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"time"
	"unicode"
	"unicode/utf8"
)

const stderrKeep = 4096

// RunSpec is one command run: the entry's argv, the working folder, the exact environment and the
// entry's limits (the run reads TimeoutS).
type RunSpec struct {
	Argv   []string
	Dir    string
	Env    []string
	Limits Limits
}

// RunResult is how a command ended. StartErr is set when the command could not start.
type RunResult struct {
	ExitCode int
	Signal   string
	TimedOut bool
	Stderr   []byte
	StartErr error
}

// execRunner runs one command to its end; the OS files supply how it leads a process tree and ends it.
type execRunner struct{}

func (execRunner) Run(ctx context.Context, spec RunSpec) RunResult {
	tctx, cancel := context.WithTimeout(ctx, time.Duration(spec.Limits.TimeoutS)*time.Second)
	defer cancel()
	cmd := exec.Command(spec.Argv[0], spec.Argv[1:]...)
	cmd.Dir, cmd.Env = spec.Dir, spec.Env
	tail := &tailBuffer{max: stderrKeep}
	cmd.Stderr = tail
	// A command that leaves a child holding stderr must not hold the job open.
	cmd.WaitDelay = 2 * time.Second
	leadGroup(cmd)
	if err := cmd.Start(); err != nil {
		return RunResult{ExitCode: -1, StartErr: err}
	}
	exited := make(chan struct{})
	go func() {
		select {
		case <-tctx.Done():
			killTree(cmd)
		case <-exited:
		}
	}()
	err := cmd.Wait()
	close(exited)
	// The command has ended; a child it left behind in its group goes too.
	endGroup(cmd)
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // Wait says this only for a command that exited 0 while a child kept stderr open
	}
	res := RunResult{Stderr: tail.bytes(), TimedOut: ctx.Err() == nil && errors.Is(tctx.Err(), context.DeadlineExceeded)}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		res.ExitCode, res.Signal = ee.ExitCode(), signalOf(ee)
	default:
		res.ExitCode = -1
	}
	return res
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	max int
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) bytes() []byte { return t.buf }

// failureMessage turns the end of stderr into the message of a failed job: control characters
// removed, at most 1024 bytes taken from the end.
func failureMessage(stderr []byte) string {
	out := make([]rune, 0, len(stderr))
	for _, r := range string(stderr) {
		switch {
		case r == '\n' || r == '\t':
			out = append(out, ' ')
		case unicode.IsControl(r) || r == utf8.RuneError:
		default:
			out = append(out, r)
		}
	}
	s := []byte(string(out))
	if len(s) > 1024 {
		s = s[len(s)-1024:]
		for len(s) > 0 && !utf8.RuneStart(s[0]) {
			s = s[1:]
		}
	}
	return string(trimSpace(s))
}

func trimSpace(b []byte) []byte {
	for len(b) > 0 && b[0] == ' ' {
		b = b[1:]
	}
	for len(b) > 0 && b[len(b)-1] == ' ' {
		b = b[:len(b)-1]
	}
	return b
}

var extByType = map[string]string{
	"audio/wav": "wav", "audio/x-wav": "wav", "audio/wave": "wav", "audio/mpeg": "mp3", "audio/flac": "flac",
	"audio/ogg": "ogg", "audio/webm": "webm", "audio/mp4": "m4a", "text/plain": "txt",
	"application/json": "json", "image/png": "png", "image/jpeg": "jpg",
}

func extOf(mediaType string) string {
	if e, ok := extByType[mediaType]; ok {
		return e
	}
	return "bin"
}

func (j Job) inputPath() string  { return filepath.Join(j.Dir, "in", "input."+extOf(j.InType)) }
func (j Job) outputName() string { return "out/result." + extOf(j.OutType) }
func (j Job) outputPath() string { return filepath.Join(j.Dir, filepath.FromSlash(j.outputName())) }
func (j Job) paramsPath() string { return filepath.Join(j.Dir, "params.json") }
func (j Job) workDir() string    { return filepath.Join(j.Dir, "work") }
func (j Job) tmpDir() string     { return filepath.Join(j.Dir, "work", "tmp") }

// opVars are the variables every OS passes: the service and the job's files.
func opVars(j Job, in Entry) []string {
	return []string{
		"OP_SERVICE=" + in.Interface,
		"OP_INPUT=" + j.inputPath(),
		"OP_INPUT_TYPE=" + j.InType,
		"OP_OUTPUT=" + j.outputPath(),
		"OP_OUTPUT_TYPE=" + j.OutType,
		"OP_PARAMS=" + j.paramsPath(),
	}
}
