package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/hosts"
	svc "barelyworkingcode/operator/internal/service"
)

// putChunk is the raw bytes of one service.put: under the node's limit, so a frame stays small.
const putChunk = 393216

var typeByExt = map[string]string{
	".wav": "audio/wav", ".mp3": "audio/mpeg", ".flac": "audio/flac", ".ogg": "audio/ogg", ".webm": "audio/webm",
	".m4a": "audio/mp4", ".txt": "text/plain", ".json": "application/json", ".png": "image/png",
	".jpg": "image/jpeg", ".jpeg": "image/jpeg",
}

type tested struct {
	Job       string `json:"job"`
	Interface string `json:"interface"`
	State     string `json:"state"`
	Type      string `json:"type"`
	Size      int64  `json:"size"`
	Out       string `json:"out,omitempty"`
	Text      string `json:"text,omitempty"`
}

func testVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "test",
		Summary: "run one file through a service and print the result",
		Usage:   "op service test <interface> <file> [--host <name>] [--out <path>] [--param <key=value>]... [--json]",
		Args: []base.Arg{
			{Name: "interface", Summary: "the service's name and version, such as stt/1", Required: true},
			{Name: "file", Summary: "the input file", Required: true},
		},
		Flags: []base.Flag{
			{Name: "--host", Value: "name", Summary: "call the service on a peer node"},
			{Name: "--out", Value: "path", Summary: "write the result to this file; required when the result is not text"},
			{Name: "--param", Value: "key=value", Repeat: true, Summary: "a param for the command; repeat for more"},
		},
		Handler: test(deps),
	}
}

func test(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		iface, file := c.Args[0], c.Args[1]
		params, err := paramsOf(c.Lists["--param"])
		if err != nil {
			return base.Result{}, err
		}
		input, err := os.ReadFile(file)
		if err != nil {
			return base.Result{}, base.Usage("pass a file you can read", "%s cannot be read: %v", file, err)
		}
		if len(input) == 0 {
			return base.Result{}, base.Usage("pass a file with content", "%s is empty", file)
		}
		host := c.Flags["--host"]
		if host == "" {
			host = hosts.Local
		}
		ctx := context.Background()
		conn, err := link.ConnectHost(ctx, deps, host, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		defer conn.Close()
		call := func(method string, params, out any) error {
			if err := conn.Call(ctx, method, params, out); err != nil {
				return link.NodeCallError(host, fmt.Errorf("%s: %w", method, err))
			}
			return nil
		}
		desc, err := describe(call, iface, host)
		if err != nil {
			return base.Result{}, err
		}
		inType, err := inputType(desc, file)
		if err != nil {
			return base.Result{}, err
		}
		if len(desc.Out) == 0 {
			return base.Result{}, base.Usage("fix ~/.op/services.json", "%s lists no out type", iface)
		}
		outPath := c.Flags["--out"]
		if outPath == "" && !strings.HasPrefix(desc.Out[0], "text/") {
			return base.Result{}, base.Usage("pass --out <path>", "%s gives %s, which is not text", iface, desc.Out[0])
		}
		return runJob(call, desc, jobInput{data: input, inType: inType, params: params, outPath: outPath, wantJSON: c.JSON})
	}
}

// paramsOf builds the params object from key=value pairs. A value that is a JSON number or a boolean
// goes as one; every other value is a string.
func paramsOf(pairs []string) (map[string]any, error) {
	out := map[string]any{}
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, base.Usage("write --param key=value", "--param %q is not key=value", kv)
		}
		out[k] = paramValue(v)
	}
	return out, nil
}

func paramValue(v string) any {
	if v == "true" || v == "false" {
		return v == "true"
	}
	if v != "" && (v[0] == '-' || v[0] >= '0' && v[0] <= '9') && json.Valid([]byte(v)) {
		return json.Number(v)
	}
	return v
}

func describe(call func(string, any, any) error, iface, host string) (svc.Descriptor, error) {
	var list svc.ListResult
	if err := call("service.list", struct{}{}, &list); err != nil {
		return svc.Descriptor{}, err
	}
	for _, d := range list.Services {
		if d.Interface == iface {
			return d, nil
		}
	}
	return svc.Descriptor{}, &base.Error{Message: fmt.Sprintf("%s offers no service %s", host, iface),
		Hint: "run: op service ls --host " + host, Code: base.CodeNotFound}
}

// inputType picks the media type of the file: the one its extension names when the service takes it,
// else the service's only input type.
func inputType(d svc.Descriptor, file string) (string, error) {
	t := typeByExt[strings.ToLower(filepath.Ext(file))]
	for _, in := range d.In {
		if in == t {
			return t, nil
		}
	}
	if len(d.In) == 1 {
		return d.In[0], nil
	}
	return "", base.Usage("name the file with an extension of one of: "+strings.Join(d.In, ", "),
		"cannot tell the media type of %s", file)
}

type jobInput struct {
	data     []byte
	inType   string
	params   map[string]any
	outPath  string
	wantJSON bool
}

func runJob(call func(string, any, any) error, d svc.Descriptor, in jobInput) (base.Result, error) {
	sub := svc.SubmitParams{Interface: d.Interface, Type: in.inType, Size: int64(len(in.data))}
	if len(in.params) > 0 {
		b, err := json.Marshal(in.params)
		if err != nil {
			return base.Result{}, base.Usage("check the --param values", "params do not encode: %v", err)
		}
		sub.Params = b
	}
	if len(in.data) <= putChunk {
		sub.Data = in.data
	}
	var sres svc.SubmitResult
	if err := call("service.submit", sub, &sres); err != nil {
		return base.Result{}, err
	}
	// The node holds the input and the result until they expire; cancel ends the job and clears both.
	defer func() { _ = call("service.cancel", svc.CancelParams{Job: sres.Job}, nil) }()

	received := sres.Received
	for received < int64(len(in.data)) {
		end := min(received+putChunk, int64(len(in.data)))
		var pres svc.PutResult
		if err := call("service.put", svc.PutParams{Job: sres.Job, Offset: received, Data: in.data[received:end]}, &pres); err != nil {
			return base.Result{}, err
		}
		received = pres.Received
	}

	after := sres.State
	var ans svc.ResultAnswer
	for {
		ans = svc.ResultAnswer{}
		if err := call("service.result", svc.ResultParams{Job: sres.Job, WaitS: svc.MaxWaitS, After: after}, &ans); err != nil {
			return base.Result{}, err
		}
		if ans.State == svc.StateDone || ans.State == svc.StateFailed || ans.State == svc.StateExpired {
			break
		}
		after = ans.State
	}
	if ans.State != svc.StateDone {
		return base.Result{}, base.Failed(failureHint(ans.Reason), "job %s: %s: %s", ans.State, ans.Reason, ans.Message)
	}
	return collect(call, sres.Job, d.Interface, ans, in)
}

func failureHint(reason string) string {
	switch reason {
	case svc.ReasonTimeout:
		return "re-add the service with a longer --timeout"
	case svc.ReasonOutputTooLarge:
		return "re-add the service with a larger --max-output"
	case svc.ReasonExit, svc.ReasonStart, svc.ReasonSignal, svc.ReasonNoOutput:
		return "run the service's command by hand to see why"
	}
	return "run the command again"
}

// collect reads the result chunk by chunk until eof. ans is the first answer, from offset 0.
func collect(call func(string, any, any) error, job, iface string, ans svc.ResultAnswer, in jobInput) (base.Result, error) {
	var text strings.Builder
	var sink io.Writer
	sink = &text
	var f *os.File
	if in.outPath != "" {
		var err error
		if f, err = os.OpenFile(in.outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err != nil {
			return base.Result{}, base.Failed("pass a path you can write", "--out %s cannot be written: %v", in.outPath, err)
		}
		defer f.Close()
		sink = f
	}
	var offset int64
	for {
		if _, err := sink.Write(ans.Data); err != nil {
			return base.Result{}, base.Failed("check the space and the path", "write the result: %v", err)
		}
		offset += int64(len(ans.Data))
		if ans.EOF {
			break
		}
		if len(ans.Data) == 0 {
			return base.Result{}, base.Failed("run the command again", "the node sent an empty chunk before the end of the result")
		}
		ans = svc.ResultAnswer{}
		if err := call("service.result", svc.ResultParams{Job: job, Offset: offset}, &ans); err != nil {
			return base.Result{}, err
		}
		if ans.State != svc.StateDone {
			return base.Result{}, base.Failed("run the command again", "job %s: the result went away", ans.State)
		}
	}
	data := tested{Job: job, Interface: iface, State: svc.StateDone, Type: ans.Type, Size: offset, Out: in.outPath}
	if f == nil {
		data.Text = text.String()
		return base.Result{Text: ensureNewline(data.Text), Data: data}, nil
	}
	return base.Result{Text: fmt.Sprintf("wrote %d bytes to %s\n", offset, in.outPath), Data: data}, nil
}

func ensureNewline(s string) string {
	if s == "" || strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}
