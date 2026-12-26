package send

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/resume"
	"barelyworkingcode/operator/internal/cli/sessions"

	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
)

const sendSources = `pass exactly one of: op send %s "…", op send %s - (read stdin), op send %s --file <path>`

const sendUsage = "op send <session> [<text> | - | --file <path>] [--image <file>]... [--topic <id>] [--json]"

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "send",
		Summary: "deliver a message to a session; exit 0 means the harness has it",
		Usage:   sendUsage,
		Args: []base.Arg{
			{Name: "session", Summary: sessions.ReachArg, Required: true},
			{Name: "text", Summary: "the message, at most 1 MiB once JSON-encoded; - reads it from stdin; optional with --image"},
		},
		Flags: []base.Flag{
			{Name: "--file", Value: "path", Summary: "read the message from this file"},
			{Name: "--image", Value: "file", Repeat: true, Summary: "attach a PNG, JPEG, GIF or WebP image, up to 700 KiB in all and 4 images; repeatable"},
			{Name: "--topic", Value: "id", Summary: "move the worker to that topic; only the operator or a chief may, and the old topic stays open; id, P#N or last 6 hex"},
		},
		Handler: func(c base.Call) (base.Result, error) {
			t, bare, search, err := sessions.ParseReachTarget(c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			t.Host = link.NodeHost(deps, t.Host)
			topicID, hasTopic := c.Flags["--topic"]
			if hasTopic {
				if topicID, err = link.TopicID(deps, c.Trace, topicID); err != nil {
					return base.Result{}, err
				}
			}
			images, err := readImages(c.Lists["--image"], sendUsage)
			if err != nil {
				return base.Result{}, err
			}
			var text string
			if _, hasFile := c.Flags["--file"]; len(images) == 0 || hasFile || len(c.Args) > 1 {
				if text, err = sendText(deps, c); err != nil {
					return base.Result{}, err
				}
			}
			if len(images) == 0 && strings.TrimSpace(text) == "" {
				return base.Result{}, base.Usage(fmt.Sprintf(sendSources, c.Args[0], c.Args[0], c.Args[0]), "the message is empty")
			}
			params := session.SendParams{Name: t.Name, Text: text, Images: images, Topic: topicID}
			if err := session.CheckSend(params); err != nil {
				return base.Result{}, sessions.TooLargeMessage(err.Error())
			}
			var res session.SendResult
			var note *queuedNote
			resumed := false
			t, err = sessions.Reach(deps, t, bare, search, c.Trace, func(t link.SessionTarget) (err error) {
				note, err = sendOrQueue(deps, t, c.Trace, params, &res)
				if !wantsResume(err, deps, c.Trace) {
					return err
				}
				if _, rerr := resume.ResumeSession(deps, t, c.Trace); rerr != nil {
					if resumeRefused(rerr) {
						return err
					}
					return rerr
				}
				resumed = true
				note, err = sendOrQueue(deps, t, c.Trace, params, &res)
				return err
			})
			if err != nil {
				return base.Result{}, err
			}
			if note != nil {
				target := t.String()
				doc := struct {
					Target string      `json:"target"`
					Queued bool        `json:"queued"`
					Outbox *queuedNote `json:"outbox"`
				}{target, true, note}
				out := fmt.Sprintf("queued %s for %s: node %s does not answer; this node sends it when %s does\n", note.ID, target, note.Host, note.Host)
				return base.Result{Text: out, Data: doc}, nil
			}
			if len(res.Images) != len(images) {
				return base.Result{}, base.Failed("run op node down, then op node up, when its sessions are idle",
					"the message was delivered, but the node ignored the images: it runs an older op")
			}
			target := sessions.AnsweredTarget(t, res.Name).String()
			recordRemoteSend(deps, c.Trace, t, target, res, params)
			doc := struct {
				session.SendResult
				Target  string `json:"target"`
				Resumed bool   `json:"resumed,omitempty"`
			}{res, target, resumed}
			lead := ""
			if resumed {
				lead = "resumed " + target + "\n"
			}
			if res.Btw != "" {
				return base.Result{Text: lead + strings.TrimRight(res.Btw, "\n") + "\n", Data: doc}, nil
			}
			if res.Queued {
				out := lead + fmt.Sprintf("queued %s for %s: it is attached; it is delivered after the detach\n", res.MessageID, target)
				return base.Result{Text: out, Data: doc, Exit: base.CodeQueued}, nil
			}
			extra := ""
			if n := len(res.Images); n > 0 {
				extra = fmt.Sprintf(", %d %s", n, plural(n, "image", "images"))
			}
			out := lead + fmt.Sprintf("delivered %s to %s (%s, %d unanswered%s)\n", res.MessageID, target, res.StateAfter, res.Unanswered, extra)
			return base.Result{Text: out, Data: doc}, nil
		},
	}
}

// resumeRefused is a resume answer that says the caller may not resume, or that the session runs: the send's own answer then stands.
func resumeRefused(err error) bool {
	var e *base.Error
	return isCode(err, base.CodeForbidden) || (errors.As(err, &e) && strings.Contains(e.Message, "so it is not resumed"))
}

func isCode(err error, code int) bool {
	var e *base.Error
	return errors.As(err, &e) && e.Code == code
}

// wantsResume says whether a refused send is one op resume may answer: the session ended (exit 11 or 10), or a
// lead was told "not paired" about an ended worker of its topic. A worker never resumes; resume decides the rest.
func wantsResume(err error, deps base.Deps, trace string) bool {
	ended := isCode(err, base.CodeNotRunning) || isCode(err, base.CodeDead)
	if !ended && !isCode(err, base.CodeForbidden) {
		return false
	}
	conn, cerr := link.ConnectLocal(context.Background(), deps, trace)
	if cerr != nil {
		return false
	}
	defer conn.Close()
	who := conn.Hello.Caller
	if who.Role == protocol.RoleWorker {
		return false
	}
	return ended || who.Lead
}

// readImages loads the --image files before any connection. It checks the file and its size only: the node
// decides the type and the structure, so both doors share one rule.
func readImages(paths []string, usage string) ([]session.ImageParams, error) {
	if len(paths) > session.MaxImages {
		return nil, base.Usage(usage, "%d images given; one message takes at most %d", len(paths), session.MaxImages)
	}
	var out []session.ImageParams
	total := 0
	for _, p := range paths {
		data, err := readImageFile(p, usage)
		if err != nil {
			return nil, err
		}
		total += len(data)
		out = append(out, session.ImageParams{Name: path.Base(filepath.ToSlash(p)), Data: data})
	}
	if len(out) > 1 && total > session.MaxImageBytes {
		return nil, base.Usage("scale the images down and send them again",
			"the images are %d bytes in all; the cap is %d bytes (700 KiB) for all images in one message", total, session.MaxImageBytes)
	}
	return out, nil
}

func readImageFile(file, usage string) ([]byte, error) {
	// Stat before open: opening a FIFO with no writer blocks forever.
	pre, err := os.Stat(file)
	if err != nil {
		return nil, base.Usage(usage, "cannot read the image file %s: %v", file, errors.Unwrap(err))
	}
	if !pre.Mode().IsRegular() {
		return nil, base.Usage(usage, "cannot read the image file %s: it is not a regular file", file)
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, base.Usage(usage, "cannot read the image file %s: %v", file, errors.Unwrap(err))
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, base.Usage(usage, "cannot read the image file %s: %v", file, errors.Unwrap(err))
	}
	if !info.Mode().IsRegular() || !os.SameFile(pre, info) {
		return nil, base.Usage(usage, "cannot read the image file %s: it is not a regular file", file)
	}
	name := path.Base(filepath.ToSlash(file))
	tooBig := func(n int64) *base.Error {
		return base.Usage("scale the image down and send it again",
			"image %q is %d bytes; the cap is %d bytes (700 KiB) for all images in one message", name, n, session.MaxImageBytes)
	}
	if info.Size() > session.MaxImageBytes {
		return nil, tooBig(info.Size())
	}
	data, err := io.ReadAll(io.LimitReader(f, session.MaxImageBytes+1))
	if err != nil {
		return nil, base.Usage(usage, "cannot read the image file %s: %v", file, errors.Unwrap(err))
	}
	if len(data) > session.MaxImageBytes {
		return nil, tooBig(int64(len(data)))
	}
	return data, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func sendText(deps base.Deps, c base.Call) (string, error) {
	file, hasFile := c.Flags["--file"]
	hint := fmt.Sprintf(sendSources, c.Args[0], c.Args[0], c.Args[0])
	switch {
	case hasFile && len(c.Args) > 1:
		return "", base.Usage(hint, "the message has two sources: the text argument and --file")
	case len(c.Args) < 2 && !hasFile:
		return "", base.Usage(hint, "no message given")
	case hasFile:
		f, err := os.Open(file)
		if err != nil {
			return "", base.Usage(hint, "cannot read the message file %s: %v", file, errors.Unwrap(err))
		}
		defer f.Close()
		return readMessage(f, "the file "+file)
	case c.Args[1] == "-":
		if deps.Stdin == nil {
			return "", base.Usage(hint, "stdin is not available")
		}
		return readMessage(deps.Stdin, "stdin")
	}
	return c.Args[1], nil
}

// readMessage reads one byte past the frame limit, so an oversized input is refused without being loaded whole.
func readMessage(r io.Reader, source string) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, protocol.MaxFrameBytes+1))
	if err != nil {
		return "", base.Usage("check the source and try again", "cannot read the message from %s: %v", source, err)
	}
	if len(b) > protocol.MaxFrameBytes {
		return "", sessions.TooLargeMessage(fmt.Sprintf("the message from %s is over %d bytes; the limit is %d bytes once encoded", source, protocol.MaxFrameBytes, protocol.MaxFrameBytes-session.FrameHeadroom))
	}
	return string(b), nil
}

// recordRemoteSend asks this node to log a send to a worker on another host in the topic that lists the worker;
// only the worker's node saw the send. The message is delivered: a refusal or a node that cannot log leaves it so.
func recordRemoteSend(deps base.Deps, trace string, t link.SessionTarget, target string, res session.SendResult, p session.SendParams) {
	if t.Host == hosts.Local || res.Queued || res.Btw != "" || strings.TrimSpace(p.Text) == "" {
		return
	}
	conn, err := link.ConnectLocal(context.Background(), deps, trace)
	if err != nil {
		return
	}
	defer conn.Close()
	// The role table refuses a worker's topic.record, so it does not ask. A lead's may name no topic but its own, and
	// the table reads the message id as a topic's, so a lead leaves it out.
	who := conn.Hello.Caller
	if who.Role == protocol.RoleWorker {
		return
	}
	if who.Lead {
		res.MessageID = ""
	}
	var out session.TopicRecordResult
	_ = conn.Call(context.Background(), "topic.record", session.TopicRecordParams{To: target, MessageID: res.MessageID, Text: p.Text}, &out)
}
