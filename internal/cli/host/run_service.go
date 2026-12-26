package host

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/hostjoin"
	"barelyworkingcode/operator/internal/cli/vault"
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
	// Worker, rm only: act only on a row with container.worker set.
	Worker     bool   `json:"worker,omitempty"`
	TailnetKey string `json:"tailnet_key,omitempty"` // up of a worker row only: a single-use join key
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
	Name string `json:"name"`
}

type lsDocument struct {
	Hosts []lsHost `json:"hosts"`
}

// RunService handles the node's container.run method: ls, show, up, down and rm of its own container rows.
type RunService struct{ deps base.Deps }

func NewRunService(deps base.Deps) *RunService { return &RunService{deps: deps} }

func (s *RunService) Register(srv *serve.Server) { srv.Handle("container.run", s.handle) }

func (s *RunService) Close(context.Context) error { return nil }

func (s *RunService) handle(ctx context.Context, req serve.Request) (any, error) {
	var p runParams
	dec := json.NewDecoder(strings.NewReader(string(req.Params)))
	dec.DisallowUnknownFields()
	bad := &protocol.Error{Code: protocol.CodeBadParams, Message: `container.run params are {"verb": "ls|show|up|down|rm", "name": "<host>", "destroy": false, "worker": false, "tailnet_key": "<key>"}`, Hint: "run: op help container"}
	if len(req.Params) == 0 || dec.Decode(&p) != nil {
		return nil, bad
	}
	switch p.Verb {
	case "ls":
	case "show", "up", "down", "rm":
		if hosts.ValidName(p.Name) != nil {
			return nil, bad
		}
	default:
		return nil, bad
	}
	if p.Worker && p.Verb != "rm" {
		return nil, bad
	}
	if req.Caller.Role == protocol.RoleChief && req.Caller.Lead && !s.leadMay(p, req.Caller.Topic) {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "a topic's PM may remove only its own topic's worker containers"}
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
			h, ok := file.Find(p.Name)
			if !ok || h.Kind != hosts.KindContainer {
				return runNotFound, "no container host " + p.Name, "", nil
			}
			if p.Worker && !h.Container.Worker {
				return runSkipped, "not a worker container", "", nil
			}
			c := base.Call{Args: []string{p.Name}, Flags: map[string]string{}, JSON: true, Trace: trace}
			handler := map[string]func(base.Deps) func(base.Call) (base.Result, error){
				"show": hostShowHandler, "up": hostUp, "down": hostDown, "rm": func(d base.Deps) func(base.Call) (base.Result, error) { return hostRmWith(d, false) },
			}[p.Verb]
			if p.Destroy && p.Verb == "rm" {
				c.Flags["--destroy"], c.Flags["--yes"] = "", ""
			}
			res, err = handler(s.deps)(c)
			if err == nil && p.Verb == "up" && p.TailnetKey != "" && h.Container.Worker {
				err = joinWorker(ctx, s.deps, h, p.TailnetKey, trace)
			}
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

// joinWorker joins a started worker's node to the tailnet: an ephemeral node drops its identity when it stops.
func joinWorker(ctx context.Context, deps base.Deps, h hosts.Host, key, trace string) error {
	conn, release, err := hostenv.HostConnect(ctx, deps, h, trace)
	if err != nil {
		return err
	}
	defer release()
	defer conn.Close()
	_, err = hostjoin.JoinNode(ctx, deps, h.Name, hostjoin.JoinWant{Name: h.Name, Tag: vault.WorkerTag, Ephemeral: true, Key: key, Trace: trace, Retry: "op container down " + h.Name + ", then op resume again"}, conn)
	return err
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
			doc.Hosts = append(doc.Hosts, lsHost{h.Name})
		}
	}
	return base.Result{Data: doc}, nil
}

// leadMay is true when a topic's PM may make this call: rm --destroy of a worker row of its own topic, or a name this
// node holds no container row of (not_found).
func (s *RunService) leadMay(p runParams, topic string) bool {
	if p.Verb != "rm" || !p.Destroy || !p.Worker {
		return false
	}
	file, err := hostenv.HostLoad(s.deps)
	if err != nil {
		return false
	}
	h, ok := file.Find(p.Name)
	if !ok || h.Kind != hosts.KindContainer {
		return true
	}
	return h.Container.Worker && h.Container.Topic != "" && h.Container.Topic == topic
}
