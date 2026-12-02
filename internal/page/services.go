package page

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/service"
	"barelyworkingcode/operator/internal/telemetry"
)

const (
	servicePeerWait  = 3 * time.Second
	servicesWait     = 5 * time.Second
	preferLocalAlias = "local"
)

type ServiceLimits struct {
	MaxInputBytes int64 `json:"max_input_bytes"`
	MaxMediaS     int   `json:"max_media_s"`
	TimeoutS      int   `json:"timeout_s"`
}

type ServiceOther struct {
	Node string `json:"node"`
	Note string `json:"note"`
}

// ServiceEntry is one interface with the provider the page uses; it holds only what service.list makes public.
type ServiceEntry struct {
	Interface string         `json:"interface"`
	Node      string         `json:"node"`
	Note      string         `json:"note"`
	External  bool           `json:"external"`
	In        []string       `json:"in"`
	Out       []string       `json:"out"`
	Limits    ServiceLimits  `json:"limits"`
	Others    []ServiceOther `json:"others"`
}

type ServicesResult struct {
	Services []ServiceEntry `json:"services"`
}

// serviceLister asks one node for its service.list answer.
type serviceLister func(ctx context.Context, node string) (json.RawMessage, error)

type offer struct {
	node string
	desc publicDescriptor
}

type publicDescriptor struct {
	Interface string   `json:"interface"`
	Note      string   `json:"note"`
	External  bool     `json:"external"`
	In        []string `json:"in"`
	Out       []string `json:"out"`
	Lifecycle string   `json:"lifecycle"`
	Mode      string   `json:"mode"`
	Limits    struct {
		MaxInputBytes int64 `json:"max_input_bytes"`
		MaxMediaS     int   `json:"max_media_s"`
		TimeoutS      int   `json:"timeout_s"`
	} `json:"limits"`
}

// servicesParams reads the optional {"prefer": {"<interface>": "<node>"}}.
func servicesParams(raw json.RawMessage) (map[string]string, *wireError) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var p struct {
		Prefer map[string]string `json:"prefer"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &wireError{Code: protocol.CodeBadParams, Message: "services params are an optional prefer object of interface to node name", Hint: `use {"prefer":{"stt/1":"gpubox"}}`}
	}
	return p.Prefer, nil
}

// services asks the local node and each eligible peer for service.list and returns one entry per interface.
// cfg is read fresh by the caller so a hand edit of page.json needs no restart.
func (s *Service) services(ctx context.Context, cfg Config, prefer map[string]string, list serviceLister) ServicesResult {
	nctx, ncancel := context.WithTimeout(ctx, nodesWait)
	nodes, err := s.source.Nodes(nctx)
	ncancel()
	if err != nil {
		return ServicesResult{Services: []ServiceEntry{}}
	}
	ctx, cancel := context.WithTimeout(ctx, servicesWait)
	defer cancel()
	var (
		mu     sync.Mutex
		offers []offer
		wg     sync.WaitGroup
	)
	for _, n := range nodes {
		if !serviceCandidate(n, cfg) {
			continue
		}
		wg.Add(1)
		go func(node string) {
			defer wg.Done()
			got := askServices(ctx, node, list)
			mu.Lock()
			offers = append(offers, got...)
			mu.Unlock()
		}(n.Name)
	}
	wg.Wait()
	return ServicesResult{Services: chooseServices(offers, cfg, prefer)}
}

// serviceCandidate: the local node always (its Self carries no roles); a peer only when online and a provider.
func serviceCandidate(n Node, cfg Config) bool {
	if n.Name == hosts.Local {
		return true
	}
	return n.Online && slices.Contains(n.Roles, service.RoleService)
}

func askServices(ctx context.Context, node string, list serviceLister) []offer {
	ctx, cancel := context.WithTimeout(ctx, servicePeerWait)
	defer cancel()
	type result struct {
		raw json.RawMessage
		err error
	}
	ch := make(chan result, 1)
	go func() {
		raw, err := list(ctx, node)
		ch <- result{raw, err}
	}()
	var r result
	select {
	case r = <-ch:
	case <-ctx.Done():
		return nil
	}
	var res struct {
		Services []publicDescriptor `json:"services"`
	}
	if r.err != nil || json.Unmarshal(r.raw, &res) != nil {
		return nil
	}
	var out []offer
	for _, d := range res.Services {
		if d.Lifecycle == service.LifecycleJob && d.Mode == service.ModeJob {
			out = append(out, offer{node, d})
		}
	}
	return out
}

func chooseServices(offers []offer, cfg Config, prefer map[string]string) []ServiceEntry {
	by := map[string][]offer{}
	for _, o := range offers {
		by[o.desc.Interface] = append(by[o.desc.Interface], o)
	}
	entries := []ServiceEntry{}
	for iface, group := range by {
		ordered := orderOffers(group, append([]string{prefer[iface]}, cfg.ServicePrefer[iface]...))
		first := ordered[0].desc
		e := ServiceEntry{
			Interface: iface, Node: ordered[0].node, Note: first.Note, External: first.External,
			In: nonNil(first.In), Out: nonNil(first.Out), Others: []ServiceOther{},
			Limits: ServiceLimits{MaxInputBytes: first.Limits.MaxInputBytes, MaxMediaS: first.Limits.MaxMediaS, TimeoutS: first.Limits.TimeoutS},
		}
		for _, o := range ordered[1:] {
			e.Others = append(e.Others, ServiceOther{Node: o.node, Note: o.desc.Note})
		}
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Interface < entries[j].Interface })
	return entries
}

// orderOffers puts the named nodes first, in order (a name that offers nothing is skipped), then the local node, then the rest by name.
func orderOffers(group []offer, named []string) []offer {
	sort.Slice(group, func(i, j int) bool {
		li, lj := group[i].node == hosts.Local, group[j].node == hosts.Local
		if li != lj {
			return li
		}
		return group[i].node < group[j].node
	})
	out := make([]offer, 0, len(group))
	taken := map[string]bool{}
	take := func(name string) {
		if name == preferLocalAlias {
			name = hosts.Local
		}
		for _, o := range group {
			if o.node == name && !taken[name] {
				taken[name] = true
				out = append(out, o)
			}
		}
	}
	for _, name := range named {
		if name != "" {
			take(name)
		}
	}
	for _, o := range group {
		take(o.node)
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// servicesFrame answers a page `services` frame; the relay reads page.json on each frame.
func (r *relay) servicesFrame(req request) {
	prefer, perr := servicesParams(req.Params)
	if perr != nil {
		r.fail(req.ID, perr.Code, perr.Message, perr.Hint)
		return
	}
	trace := req.Trace
	if !traceRe.MatchString(trace) {
		trace = telemetry.NewTrace()
	}
	cfg, _, err := LoadConfig(r.svc.opts.StateDir)
	if err != nil {
		r.svc.logAction(req.Method, hosts.Local, trace, err)
		r.fail(req.ID, protocol.CodeBadParams, err.Error(), fixHint)
		return
	}
	list := func(ctx context.Context, node string) (json.RawMessage, error) {
		conn, err := r.conn(node)
		if err != nil {
			return nil, err
		}
		var res json.RawMessage
		if err := conn.CallTrace(ctx, trace, "service.list", nil, &res); err != nil {
			var perr *protocol.Error
			if !errors.As(err, &perr) {
				r.drop(node, conn)
			}
			return nil, err
		}
		return res, nil
	}
	res := r.svc.services(r.ctx, cfg, prefer, list)
	r.svc.logAction(req.Method, hosts.Local, trace, nil)
	b, _ := json.Marshal(res)
	r.reply(answer{ID: req.ID, Result: b})
}
