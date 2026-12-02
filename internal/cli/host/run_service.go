package host

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const (
	runOK       = "ok"
	runNotFound = "not_found"
	runSkipped  = "skipped"
	runFailed   = "failed"
)

type runParams struct {
	Verb    string `json:"verb"`
	Name    string `json:"name"`
	Destroy bool   `json:"destroy"`
}

// runResult is the answer of container.run; Result is the verb's --json document.
type runResult struct {
	Node   string          `json:"node,omitempty"` // set by the chief, not on the wire
	State  string          `json:"state"`
	Reason string          `json:"reason"`
	Text   string          `json:"text"`
	Result json.RawMessage `json:"result"`
}

type lsHost struct {
	Name     string `json:"name"`
	Template string `json:"template"`
	Revision string `json:"revision"`
}

type lsDocument struct {
	Hosts []lsHost `json:"hosts"`
}

// RunService handles the node's container.run method: ls, show, down and rm of its own container rows.
type RunService struct{ deps base.Deps }

func NewRunService(deps base.Deps) *RunService { return &RunService{deps: deps} }

func (s *RunService) Register(srv *serve.Server) { srv.Handle("container.run", s.handle) }

func (s *RunService) Close(context.Context) error { return nil }

func (s *RunService) handle(ctx context.Context, req serve.Request) (any, error) {
	var p runParams
	dec := json.NewDecoder(strings.NewReader(string(req.Params)))
	dec.DisallowUnknownFields()
	bad := &protocol.Error{Code: protocol.CodeBadParams, Message: `container.run params are {"verb": "ls|show|down|rm", "name": "<host>", "destroy": false}`, Hint: "run: op help container"}
	if len(req.Params) == 0 || dec.Decode(&p) != nil {
		return nil, bad
	}
	switch p.Verb {
	case "ls":
	case "show", "down", "rm":
		if hosts.ValidName(p.Name) != nil {
			return nil, bad
		}
	default:
		return nil, bad
	}
	var out runResult
	out.State, out.Reason, out.Text, out.Result = s.run(ctx, req.Trace, p)
	return out, nil
}

func (s *RunService) run(ctx context.Context, trace string, p runParams) (state, reason, text string, doc json.RawMessage) {
	var res base.Result
	var err error
	if p.Verb == "ls" {
		res, err = s.ls()
	} else {
		var file hosts.File
		if file, err = hostenv.HostLoad(s.deps); err == nil {
			if h, ok := file.Find(p.Name); !ok || h.Kind != hosts.KindContainer {
				return runNotFound, "no container host " + p.Name, "", nil
			}
			c := base.Call{Args: []string{p.Name}, Flags: map[string]string{}, JSON: true, Trace: trace}
			handler := map[string]func(base.Deps) func(base.Call) (base.Result, error){
				"show": hostShowHandler, "down": hostDown, "rm": func(d base.Deps) func(base.Call) (base.Result, error) { return hostRmWith(d, false) },
			}[p.Verb]
			if p.Destroy && p.Verb == "rm" {
				c.Flags["--destroy"], c.Flags["--yes"] = "", ""
			}
			res, err = handler(s.deps)(c)
		}
	}
	if err != nil {
		var be *base.Error
		switch {
		case errors.As(err, &be) && be.Code == base.CodeRuntimeUnavailable:
			return runSkipped, "no container engine", "", nil
		case errors.As(err, &be) && be.Code == base.CodeNotFound:
			return runNotFound, be.Message, "", nil
		}
		return runFailed, err.Error(), "", nil
	}
	doc, err = json.Marshal(res.Data)
	if err != nil {
		return runFailed, err.Error(), "", nil
	}
	return runOK, "", res.Text, doc
}

// ls lists this node's container rows.
func (s *RunService) ls() (base.Result, error) {
	file, err := hostenv.HostLoad(s.deps)
	if err != nil {
		return base.Result{}, err
	}
	doc := lsDocument{Hosts: []lsHost{}}
	for _, h := range file.Hosts {
		if h.Kind == hosts.KindContainer {
			doc.Hosts = append(doc.Hosts, lsHost{h.Name, h.Container.Template, h.Container.TemplateRevision})
		}
	}
	return base.Result{Data: doc}, nil
}
