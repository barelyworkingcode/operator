package session

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// keepRotated is how many older log files the logger keeps: op.jsonl.1 to op.jsonl.5.
const keepRotated = 5

type LogsParams struct {
	Name   string `json:"name"`
	Follow bool   `json:"follow"`
	Event  string `json:"event"`
}

// LogsEvent holds log lines as the logger wrote them, oldest first.
type LogsEvent struct {
	Lines []string `json:"lines"`
}

type LogsResult struct {
	Name string `json:"name"`
}

// logFilter keeps the lines of one session, and of one op.
type logFilter struct {
	session string
	event   string
}

func (f logFilter) keep(line []byte) bool {
	var l struct {
		Op      string `json:"op"`
		Session string `json:"session"`
	}
	if json.Unmarshal(line, &l) != nil || l.Session != f.session {
		return false
	}
	if f.event != "" && l.Op != f.event && !strings.HasPrefix(l.Op, f.event+".") {
		return false
	}
	return true
}

// logs sends the lines of the node's log that are about one session: the rotated files from the
// oldest, then the current one. With follow it keeps sending the lines the node writes, across
// a rotation, until the caller goes away.
func (m *Manager) logs(ctx context.Context, req serve.Request, st *serve.Stream) (any, error) {
	var p LogsParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`logs params are {"name", "follow", "event"}`)
	}
	filter := logFilter{session: p.Name, event: p.Event}
	if _, _, err := m.Lookup(p.Name); err != nil {
		return nil, err
	}
	if m.logPath == "" || (p.Follow && m.tap == nil) {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node keeps no log to read", Hint: "run: op node down, then op node up"}
	}
	send := func(lines []string) error {
		for _, chunk := range chunkLines(lines, MaxLinesFrameBytes) {
			if err := st.Event(LogsEvent{Lines: chunk}); err != nil {
				return err
			}
		}
		return nil
	}

	// The tap channel comes before the first read: a line written after it wakes the next pass.
	var wake <-chan struct{}
	if p.Follow {
		wake = m.tap.Changed()
	}
	lf := &logFile{path: m.logPath, filter: filter}
	defer lf.close()
	lines, err := lf.open()
	if err != nil {
		return nil, logReadFailed(m.logPath, err)
	}
	if err := send(lines); err != nil {
		return nil, err
	}
	if !p.Follow {
		return LogsResult{Name: p.Name}, nil
	}
	for {
		lines, err := lf.advance()
		if err != nil {
			return nil, logReadFailed(m.logPath, err)
		}
		if err := send(lines); err != nil {
			return nil, err
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-st.Done():
			return nil, nil
		}
		wake = m.tap.Changed()
	}
}

func logReadFailed(path string, err error) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("cannot read %s: %v", path, err), Hint: "check the permissions of " + path}
}

// logFile follows the log across rotations. It holds the file the lines came from last, so it
// can read that file to its end after the path names another one.
type logFile struct {
	path   string
	filter logFilter
	cur    *os.File
	info   os.FileInfo
	off    int64
}

func (lf *logFile) close() {
	if lf.cur != nil {
		lf.cur.Close()
		lf.cur = nil
	}
}

func rotatedName(path string, i int) string { return path + "." + strconv.Itoa(i) }

// open reads the history: the rotated files from the oldest, then the current one, which it
// keeps. The files are opened first and checked against their names, so a rotation that runs
// meanwhile makes it look again, never read a file twice.
func (lf *logFile) open() ([]string, error) {
	var files []*os.File
	closeAll := func() {
		for _, f := range files {
			f.Close()
		}
		files = nil
	}
	defer closeAll()
	for attempt := 0; attempt < 3; attempt++ {
		closeAll()
		stable := true
		for i := keepRotated; i >= 0; i-- {
			name := lf.path
			if i > 0 {
				name = rotatedName(lf.path, i)
			}
			f, err := os.Open(name)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			files = append(files, f)
			if fi, serr := os.Stat(name); serr != nil || !sameFile(f, fi) {
				stable = false
			}
		}
		if stable {
			break
		}
	}
	var out []string
	for n, f := range files {
		lines, off, err := lf.readFrom(f, 0)
		if err != nil {
			return nil, err
		}
		out = append(out, lines...)
		if n == len(files)-1 && f.Name() == lf.path {
			fi, err := f.Stat()
			if err != nil {
				return nil, err
			}
			lf.cur, lf.info, lf.off = f, fi, off
			files = files[:n] // kept open
		}
	}
	return out, nil
}

func sameFile(f *os.File, fi os.FileInfo) bool {
	own, err := f.Stat()
	return err == nil && os.SameFile(own, fi)
}

// advance reads what the node wrote since the last call. When the path names another file than
// the one held, it reads the held file to its end, then every rotated file written after it,
// then the new file from its start.
func (lf *logFile) advance() ([]string, error) {
	var out []string
	if lf.cur != nil {
		lines, off, err := lf.readFrom(lf.cur, lf.off)
		if err != nil {
			return nil, err
		}
		out, lf.off = lines, off
	}
	fi, err := os.Stat(lf.path)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil // the path is missing: keep the held file until it is there
	}
	if err != nil {
		return nil, err
	}
	if lf.cur != nil && os.SameFile(lf.info, fi) {
		return out, nil
	}
	if lf.cur != nil {
		for _, name := range lf.rotatedSince() {
			f, err := os.Open(name)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			lines, _, rerr := lf.readFrom(f, 0)
			f.Close()
			if rerr != nil {
				return nil, rerr
			}
			out = append(out, lines...)
		}
	}
	lf.close()
	f, err := os.Open(lf.path)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	lines, off, err := lf.readFrom(f, 0)
	if err != nil {
		f.Close()
		return nil, err
	}
	own, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	lf.cur, lf.info, lf.off = f, own, off
	return append(out, lines...), nil
}

// rotatedSince names the rotated files that were written after the held one, oldest first. The
// held file is among them under a higher number, unless more rotations passed than the logger
// keeps: then every rotated file is newer.
func (lf *logFile) rotatedSince() []string {
	held := keepRotated + 1
	for i := 1; i <= keepRotated; i++ {
		if fi, err := os.Stat(rotatedName(lf.path, i)); err == nil && os.SameFile(lf.info, fi) {
			held = i
			break
		}
	}
	var names []string
	for i := held - 1; i >= 1; i-- {
		names = append(names, rotatedName(lf.path, i))
	}
	return names
}

// readFrom gives the lines of f after off that the filter keeps, and the offset past the last
// whole line. A last line with no newline is still being written.
func (lf *logFile) readFrom(f *os.File, off int64) ([]string, int64, error) {
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, off, err
	}
	var out []string
	br := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, off, nil
			}
			return out, off, err
		}
		off += int64(len(line))
		line = line[:len(line)-1]
		if lf.filter.keep(line) {
			out = append(out, string(line))
		}
	}
}
