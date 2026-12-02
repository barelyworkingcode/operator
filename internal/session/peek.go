package session

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const (
	DefaultPeekLines = 40
	MaxPeekLines     = 1000
)

type PeekParams struct {
	Name    string `json:"name"`
	Lines   int    `json:"lines"`
	NoTools bool   `json:"no_tools,omitempty"`
}

type PeekResult struct {
	Name  string   `json:"name"`
	State State    `json:"state"`
	Lines []string `json:"lines"`
}

func (m *Manager) peek(_ context.Context, req serve.Request) (any, error) {
	var p PeekParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`peek params are {"name", "lines"}`)
	}
	if p.Lines == 0 {
		p.Lines = DefaultPeekLines
	}
	if p.Lines < 1 || p.Lines > MaxPeekLines {
		return nil, badParams("lines is 1 to %d", MaxPeekLines)
	}
	rec, run, err := m.Lookup(p.Name)
	if err != nil {
		return nil, err
	}
	if isTerminalSession(rec) {
		lines := []string{}
		if tp, ok := run.(Terminal); ok && !rec.Status().State.Ended() {
			lines = fitLines(lastN(screenLines(tp.Viewers().Tail()), p.Lines), MaxLinesFrameBytes)
		}
		return PeekResult{Name: p.Name, State: rec.Status().State, Lines: lines}, nil
	}
	a, err := adapterOf(rec)
	if err != nil {
		return nil, err
	}
	state := rec.Status().State
	raw, _, err := readLines(filepath.Join(rec.Dir(), outFile), 0)
	if err != nil {
		return nil, readFailed(rec, err)
	}
	return PeekResult{Name: p.Name, State: state, Lines: fitLines(lastN(render(a, raw, p.NoTools), p.Lines), MaxLinesFrameBytes)}, nil
}

func lastN(lines []string, n int) []string {
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if lines == nil {
		lines = []string{}
	}
	return lines
}

func adapterOf(rec *Record) (adapter.Adapter, error) {
	a, ok := adapter.Lookup(rec.Meta().Adapter)
	if !ok {
		return nil, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("session %s has no adapter %q", rec.Name(), rec.Meta().Adapter),
			Hint: "run: op stop " + rec.Name(),
		}
	}
	return a, nil
}

func readFailed(rec *Record, err error) *protocol.Error {
	return &protocol.Error{
		Code: protocol.CodeFailed, Message: fmt.Sprintf("cannot read the files of session %s: %v", rec.Name(), err),
		Hint: "check the permissions of " + rec.Dir(),
	}
}

// render turns harness output lines into the readable lines of peek and watch.
func render(a adapter.Adapter, raw [][]byte, noTools bool) []string {
	var out []string
	for _, line := range raw {
		suffix := "" // a wrapped message is one record, so a forged block cannot outlive its record
		rec := a.Parse(line)
		for i, l := range rec.Lines {
			if noTools && slices.Contains(rec.ToolLines, i) {
				continue
			}
			l, suffix = markImageLine(l, suffix)
			out = append(out, l)
		}
		out = append(out, assetMarks(rec)...)
	}
	return out
}

var (
	echoedOpen  = regexp.MustCompile(`^> <op-(?:directive|message)-([0-9a-f]{6})[ >]`)
	echoedClose = regexp.MustCompile(`^> </op-(?:directive|message)-([0-9a-f]{6})>$`)
	echoedImage = regexp.MustCompile(`^> <op-image-([0-9a-f]{6}) id="m-[0-9]{6}-[1-4]" name="([A-Za-z0-9._ -]*)" type=`)
)

// markImageLine shows an echoed image line as "> [image: <label>]". suffix is the suffix of the
// block now open, or "" between blocks. Only a line outside a block can open one, and only its own
// closing line ends it, so body text cannot open a block or forge an image line.
func markImageLine(l, suffix string) (string, string) {
	if suffix == "" {
		if m := echoedOpen.FindStringSubmatch(l); m != nil {
			return l, m[1]
		}
		return l, suffix
	}
	if m := echoedClose.FindStringSubmatch(l); m != nil && m[1] == suffix {
		return l, ""
	}
	if m := echoedImage.FindStringSubmatch(l); m != nil && m[1] == suffix {
		return "> [image: " + m[2] + "]", suffix
	}
	return l, suffix
}

// readLines gives the whole lines of a journal after offset, and the offset past the last one.
// A last line with no newline is still being written; the next read returns it whole.
func readLines(path string, offset int64) ([][]byte, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, offset, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, offset, err
	}
	var lines [][]byte
	br := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return lines, offset, nil
			}
			return lines, offset, err
		}
		offset += int64(len(line))
		lines = append(lines, line[:len(line)-1])
	}
}
