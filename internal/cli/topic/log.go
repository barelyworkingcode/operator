package topic

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/topic"
)

const logPage = 1000

// topicLog is op topic log <id|general>. It reads the log a page at a time.
func topicLog(deps base.Deps, c base.Call) (base.Result, error) {
	id := c.Args[0]
	if id != topic.GeneralID {
		if err := checkID(id); err != nil {
			return base.Result{}, err
		}
	}
	return readPages(deps, c, id, "log", "line", logPage,
		func(after int) ([]topic.Line, int, error) {
			var all []topic.Line
			last := after
			for {
				var res session.TopicLogResult
				if err := link.CallLocal(deps, c, "topic.log", session.TopicLogParams{ID: id, After: last, Limit: logPage}, &res); err != nil {
					return nil, last, err
				}
				all, last = append(all, res.Lines...), res.Last
				if !res.More {
					return all, last, nil
				}
			}
		},
		func(ln topic.Line) int { return ln.N }, lineText)
}

// readPages reads a topic's log or audit a page at a time from --after, and writes each entry as a JSON
// line with --json or collects its text.
func readPages[L any](deps base.Deps, c base.Call, id, cmd, noun string, page int,
	fetch func(after int) (lines []L, last int, err error), num func(L) int, text func(L) string) (base.Result, error) {
	after := 0
	if v, ok := c.Flags["--after"]; ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return base.Result{}, base.Usage("op topic "+cmd+" <id> --after <n>", "%q is not a "+noun+" number", v)
		}
		after = n
	}
	var out strings.Builder
	last := after
	for {
		lines, next, err := fetch(last)
		if err != nil {
			return base.Result{}, err
		}
		for _, ln := range lines {
			if c.JSON {
				b, err := json.Marshal(ln)
				if err != nil {
					return base.Result{}, base.Failed("", "encode "+cmd+" "+noun+" %d: %v", num(ln), err)
				}
				if err := base.WriteLine(deps, string(b)); err != nil {
					return base.Result{}, base.Failed("check where stdout goes", "write to stdout: %v", err)
				}
				continue
			}
			out.WriteString(text(ln))
		}
		last = next
		if len(lines) < page {
			break
		}
	}
	if !c.JSON && out.Len() == 0 {
		out.WriteString("no " + cmd + " " + noun + "s\n")
	}
	return base.Result{Text: out.String(), Data: logDone{ID: id, Last: last}}, nil
}

// logDone is the result of op topic log. With --json the lines are already on stdout, and it tells the
// dispatcher to add nothing after them.
type logDone struct {
	ID   string `json:"id"`
	Last int    `json:"last"`
}

func (logDone) JSONLinesOnly() {}

// lineText is one line of the log as a person reads it.
func lineText(ln topic.Line) string {
	at := ln.Time.UTC().Format(time.RFC3339)
	switch ln.Kind {
	case "tool":
		state := "ok"
		if ln.Failed {
			state = "failed"
		}
		return fmt.Sprintf("%s  tool %s %s\n", at, oneLine(ln.Tool), state)
	case "event":
		verb := map[string]string{"start": "started", "stop": "stopped", "resume": "resumed"}[ln.Event]
		if verb == "" {
			verb = oneLine(ln.Event)
		}
		return fmt.Sprintf("%s  %s %s\n", at, oneLine(ln.Session), verb)
	}
	first, _, _ := strings.Cut(strings.TrimSpace(ln.Text), "\n")
	return fmt.Sprintf("%s  %s -> %s  %s\n", at, oneLine(ln.From), oneLine(ln.To), oneLine(first))
}
