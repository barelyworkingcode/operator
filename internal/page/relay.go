package page

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/chiefdir"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/peerworkers"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/service"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/workers"
)

const (
	maxInFlight = 64
	dialTimeout = 15 * time.Second
	nodesWait   = 12 * time.Second
)

// relayed are the only methods a page frame may reach.
var relayed = map[string]bool{
	"ps": true, "transcript": true, "events": true, "changes": true,
	"send": true, "slash": true, "answer": true, "stop": true, "cancel": true, "resume": true,
	"terminal": true, "attach": true, "clear": true, "kill": true, "rename": true, "start": true, "tools": true, "image": true, "asset": true, "refusals": true, "asks": true, "approve": true, "project.ls": true, "project.put": true,
	"topic.ls": true, "topic.log": true, "topic.new": true, "topic.done": true, "topic.reopen": true, "topic.summary": true,
	"goal.ls": true, "schedule.ls": true, "schedule.rm": true,
	"service.list": true, "service.submit": true, "service.put": true, "service.result": true, "service.cancel": true,
}

// terminalControls are the only control kinds a browser may send on an open terminal stream.
var terminalControls = map[string]bool{"take": true, "release": true, "detach": true, "resize": true, "unsize": true}

var traceRe = regexp.MustCompile(`^[0-9a-f]{1,32}$`)

type request struct {
	ID     json.RawMessage `json:"id"`
	Node   string          `json:"node"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Trace  string          `json:"trace"`

	// A frame on an open terminal stream: Type is data, control or end, and Method is empty.
	Type    string          `json:"type"`
	Data    []byte          `json:"data"`
	Control json.RawMessage `json:"control"`
}

type wireError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

type answer struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Event  json.RawMessage `json:"event,omitempty"`
	Error  *wireError      `json:"error,omitempty"`
	Data   []byte          `json:"data,omitempty"`
	End    bool            `json:"end,omitempty"`
}

// relay turns the frames of one browser into requests on connections of its own, one per node.
type relay struct {
	svc *Service
	ws  *wsConn
	ctx context.Context

	wg   sync.WaitGroup
	slot chan struct{}

	dialMu sync.Mutex
	mu     sync.Mutex
	conns  map[string]*client.Conn
	terms  map[string]*termStream // open terminal streams by frame id

	following bool // a nodes follow is open on this socket

	ownerVerified bool
	device        string // the paired app whose key opened this socket; empty for a browser
	human         string // the label of the direct-admitted human-<label> device that opened this socket, or ""
}

type termStream struct {
	s         *client.ByteStream
	node      string
	trace     string
	challenge string // what a device socket's next take signs; every take spends it
}

func newRelay(svc *Service, ws *wsConn, ctx context.Context, ownerVerified bool, device, human string) *relay {
	return &relay{svc: svc, ws: ws, ctx: ctx, ownerVerified: ownerVerified, device: device, human: human, slot: make(chan struct{}, maxInFlight), conns: map[string]*client.Conn{}, terms: map[string]*termStream{}}
}

func (r *relay) reply(a answer) {
	b, err := json.Marshal(a)
	if err != nil {
		b, _ = json.Marshal(answer{ID: a.ID, Error: &wireError{Code: protocol.CodeFailed, Message: "encode the answer"}})
	}
	_ = r.ws.writeText(b)
}

func (r *relay) fail(id json.RawMessage, code, msg, hint string) {
	r.reply(answer{ID: id, Error: &wireError{Code: code, Message: msg, Hint: hint}})
}

func (r *relay) failWire(id json.RawMessage, err *wireError) {
	r.fail(id, err.Code, err.Message, err.Hint)
}

func validTrace(trace string) string {
	if !traceRe.MatchString(trace) {
		return telemetry.NewTrace()
	}
	return trace
}

func (r *relay) handle(msg []byte) {
	var req request
	if err := json.Unmarshal(msg, &req); err == nil && req.Method == "" && req.Type != "" && len(req.ID) > 0 {
		r.terminalFrame(req)
		return
	}
	if err := json.Unmarshal(msg, &req); err != nil || len(req.ID) == 0 || req.Method == "" {
		r.fail(req.ID, protocol.CodeBadFrame, "a frame is a JSON object with id, node, method and params", "")
		return
	}
	if req.Method != "nodes" && req.Method != "usage" && req.Method != "services" && req.Method != "mockups" && req.Method != "files" && req.Method != "count" && !relayed[req.Method] {
		r.fail(req.ID, protocol.CodeForbidden, fmt.Sprintf("the page may not call %q", req.Method), "")
		return
	}
	select {
	case r.slot <- struct{}{}:
	default:
		r.fail(req.ID, protocol.CodeFailed, "too many requests in flight", "wait for an answer")
		return
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() { <-r.slot }()
		r.run(req)
	}()
}

func (r *relay) run(req request) {
	if req.Method == "count" {
		r.countFrame(req)
		return
	}
	if req.Method == "files" {
		r.filesFrame(req)
		return
	}
	if req.Method == "mockups" {
		r.mockupsFrame(req)
		return
	}
	if req.Method == "services" {
		r.servicesFrame(req)
		return
	}
	if req.Method == "usage" {
		follow, perr := nodesFollow(req.Params)
		if perr != nil {
			r.failWire(req.ID, perr)
			return
		}
		r.usage(req, follow)
		return
	}
	if req.Method == "nodes" {
		follow, perr := nodesFollow(req.Params)
		switch {
		case perr != nil:
			r.failWire(req.ID, perr)
		case follow:
			r.followNodes(req)
		default:
			r.listNodes(req)
		}
		return
	}
	node := req.Node
	if node == "" {
		node = hosts.Local
	}
	trace := validTrace(req.Trace)
	if req.Method == "approve" && node == hosts.Local && r.human != "" && r.approveGrant(req, trace) {
		return
	}
	if (req.Method == "topic.done" || req.Method == "topic.reopen") && node != hosts.Local {
		r.fail(req.ID, protocol.CodeForbidden, "the page closes and reopens only this node's topics", "run op "+strings.Replace(req.Method, "topic.", "topic ", 1)+" <id> on that node")
		return
	}
	if req.Method == "goal.ls" && node != hosts.Local {
		r.fail(req.ID, protocol.CodeForbidden, "the page lists only this node's goals", "run op goal ls on that node")
		return
	}
	if (req.Method == "schedule.ls" || req.Method == "schedule.rm") && node != hosts.Local {
		r.fail(req.ID, protocol.CodeForbidden, "the page lists and removes only this node's schedules", "run op schedule ls|rm on that node")
		return
	}
	var frame map[string]any
	var projectName string
	if check, ok := frameChecks[req.Method]; ok {
		var perr *wireError
		if frame, perr = check(req.Params); perr != nil {
			r.failWire(req.ID, perr)
			return
		}
		if req.Method == "project.put" {
			if proj, ok := frame["project"].(map[string]any); ok {
				proj["scope"] = project.ScopeLocal
				proj["node"] = selfNodeName(r.svc.opts.StateDir)
			}
		}
		if req.Method == "start" {
			if perr := r.startHostCheck(node, frame); perr != nil {
				r.failWire(req.ID, perr)
				return
			}
		}
		if name, byName := frame["name"].(string); byName && req.Method == "start" {
			projectName = name
			if node == hosts.Local {
				req.Method = "project.start"
			} else if method, peerFrame, perr := r.peerProjectStart(node, name); perr != nil {
				r.failWire(req.ID, perr)
				return
			} else {
				req.Method, frame = method, peerFrame
			}
		}
	}
	var resumeName string
	if req.Method == "resume" {
		// Only the name is read: the browser's own secrets, in any letter case or type, never reach the node.
		var p struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			msg, hint := resumeRefusal(req.Params)
			r.fail(req.ID, protocol.CodeBadParams, msg, hint)
			return
		}
		resumeName = p.Name
	}
	var params any
	if len(req.Params) > 0 && string(req.Params) != "null" {
		params = req.Params
	}
	var secrets []session.Secret
	if projectName == "" {
		skipHostSecrets := false
		if req.Method == "start" && node != hosts.Local {
			peer, err := r.conn(node)
			if err != nil {
				r.logAction(req.Method, node, trace, projectName, frame, err)
				r.fail(req.ID, protocol.CodeFailed, fmt.Sprintf("reach node %s: %v", node, err), "")
				return
			}
			peerMode, werr := r.peerWorkerMode(peer, node)
			if werr != nil {
				r.logAction(req.Method, node, trace, projectName, frame, errors.New(werr.Message))
				r.failWire(req.ID, werr)
				return
			}
			skipHostSecrets = peerMode.Contained()
		}
		if skipHostSecrets {
			if werr, err := r.attachWorkerJoinKey(node, frame); werr != nil {
				r.logAction(req.Method, node, trace, projectName, frame, err)
				r.failWire(req.ID, werr)
				return
			}
		} else {
			var launchErr *wireError
			secrets, launchErr = r.launchSecrets(req.Method, node)
			if launchErr != nil {
				r.failWire(req.ID, launchErr)
				return
			}
		}
	}
	conn, err := r.conn(node)
	if err != nil {
		r.logAction(req.Method, node, trace, projectName, frame, err)
		r.fail(req.ID, protocol.CodeFailed, fmt.Sprintf("reach node %s: %v", node, err), "")
		return
	}
	switch req.Method {
	case "start", "project.start", "project.put", "topic.new":
		params = frame
	case "tools", "project.ls", "refusals", "asks", "topic.ls", "goal.ls", "service.list":
		params = map[string]any{}
	case "resume":
		if perr := r.resumeHostCheck(conn, node, resumeName); perr != nil {
			r.failWire(req.ID, perr)
			return
		}
		params = session.ResumeParams{Name: resumeName, Secrets: secrets}
	}
	if build, ok := paramBuilders[req.Method]; ok && (params != nil || alwaysBuildParams[req.Method]) {
		built, perr := build(req.Params)
		if perr != nil {
			r.failWire(req.ID, perr)
			return
		}
		params = built
	}
	localOwner := r.ownerVerified && node == hosts.Local
	switch p := params.(type) {
	case session.SendParams:
		// Only the relay says a send is passkey-signed, and only for this node.
		p.Signed = localOwner
		params = p
	case session.StopParams:
		// Only the relay says the owner is signed in, and only for this node.
		params = session.StopParams{Name: p.Name, OwnerStop: localOwner}
	case session.SlashParams:
		p.OwnerStop = localOwner
		params = p
	}
	if len(secrets) > 0 && req.Method == "start" {
		outbound := map[string]any{}
		for k, v := range frame {
			outbound[k] = v
		}
		outbound["secrets"] = secrets
		params = outbound
	}
	if req.Method == "terminal" || req.Method == "attach" {
		var p struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(req.Params, &p)
		params = map[string]any{"name": p.Name, "trace": trace}
		if req.Method == "attach" { // the Terminal toggle of a chat session: a follower, so keys wait for take
			params = map[string]any{"name": p.Name, "trace": trace, "follow": true}
		}
		r.runTerminal(req, conn, node, trace, params)
		return
	}
	res, err := r.callOrStream(conn, req.ID, trace, req.Method, params, req.Method == "events" || req.Method == "changes")
	r.logAction(req.Method, node, trace, projectName, frame, err)
	if r.ctx.Err() != nil {
		return
	}
	if err != nil {
		r.failCall(req.ID, node, conn, err, "node "+node, func(perr *protocol.Error) (string, string) {
			msg, hint := perr.Message, perr.Hint
			if !textSafeCodes[perr.Code] && req.Method != "project.put" && projectName != "" {
				msg, hint = projectStartRefusal(perr, projectName)
			}
			if req.Method == "resume" && secretCodes[perr.Code] {
				msg, hint = resumeRefusal(req.Params)
			}
			return msg, hint
		})
		return
	}
	if req.Method == "project.ls" {
		res = pageProjects(res, conn.Hello.Name, r.svc.chiefIssueURL())
	}
	if len(res) == 0 {
		res = json.RawMessage("null")
	}
	r.reply(answer{ID: req.ID, Result: res})
}

func (r *relay) attachWorkerJoinKey(node string, frame map[string]any) (*wireError, error) {
	source, ok := r.svc.source.(LaunchSecrets)
	if !ok {
		return nil, nil
	}
	key, hasKey, err := source.WorkerJoinKey(r.ctx)
	if err != nil {
		return &wireError{Code: protocol.CodeFailed, Message: "could not get a tailnet key for the worker on " + node, Hint: "run on this machine: op setup"}, err
	}
	if hasKey {
		frame["tailnet_key"] = key
	}
	return nil, nil
}

func (r *relay) callOrStream(conn *client.Conn, reqID json.RawMessage, trace, method string, params any, stream bool) (json.RawMessage, error) {
	var res json.RawMessage
	if stream {
		onEvent := func(raw json.RawMessage) error {
			r.reply(answer{ID: reqID, Event: append(json.RawMessage(nil), raw...)})
			return nil
		}
		err := conn.Stream(r.ctx, method, params, onEvent, &res)
		if errors.Is(err, client.ErrStreamEnded) {
			err = nil
		}
		return res, err
	}
	err := conn.CallTrace(r.ctx, trace, method, params, &res)
	return res, err
}

func (r *relay) failCall(reqID json.RawMessage, node string, conn *client.Conn, err error, transportPrefix string, rewrite func(*protocol.Error) (string, string)) {
	if r.ctx.Err() != nil {
		return
	}
	var perr *protocol.Error
	if errors.As(err, &perr) {
		msg, hint := perr.Message, perr.Hint
		if rewrite != nil {
			msg, hint = rewrite(perr)
		}
		r.fail(reqID, perr.Code, msg, hint)
		return
	}
	r.drop(node, conn)
	r.fail(reqID, protocol.CodeFailed, fmt.Sprintf("%s: %v", transportPrefix, err), "")
}

// startHostCheck applies the allowed-hosts list to a page start: a project card by its name; a folder, unless
// the tool is a terminal, by the project of the container host, else the project whose folder it is. It dials nothing.
func (r *relay) startHostCheck(node string, frame map[string]any) *wireError {
	place, placeProject, err := peerworkers.Place(r.svc.opts.StateDir, node)
	if err != nil {
		return workerRecordsError(node)
	}
	if name, byName := frame["name"].(string); byName {
		return r.checkProjectHost(place, name, "")
	}
	dir, _ := frame["dir"].(string)
	tool, _ := frame["tool"].(map[string]any)
	toolName, _ := tool["name"].(string)
	if r.terminalTool(node, toolName) {
		return nil
	}
	if placeProject != "" {
		return r.checkProjectHost(place, placeProject, "")
	}
	return r.checkProjectHost(place, "", dir)
}

func workerRecordsError(node string) *wireError {
	return &wireError{Code: protocol.CodeFailed, Message: "could not read the worker records of " + node, Hint: "run on this machine: op container show " + node}
}

// terminalTool reports whether name is a terminal on node in this node's record of the node's tools.
func (r *relay) terminalTool(node, name string) bool {
	if name == "shell" {
		return true
	}
	file, err := hosts.Load(r.svc.opts.StateDir)
	if err != nil {
		return false
	}
	row, ok := file.Find(node)
	if !ok {
		return false
	}
	for _, t := range row.Tools {
		if t.Name == name {
			return t.Adapter == "terminal"
		}
	}
	return false
}

// resumeHostCheck applies the allowed-hosts list to a page resume of a project worker's session.
func (r *relay) resumeHostCheck(conn *client.Conn, node, name string) *wireError {
	place, placeProject, err := peerworkers.Place(r.svc.opts.StateDir, node)
	if err != nil {
		return workerRecordsError(node)
	}
	if placeProject != "" {
		return r.checkProjectHost(place, placeProject, "")
	}
	var rows session.PsResult
	if err := conn.Call(r.ctx, "ps", session.PsParams{}, &rows); err != nil {
		return &wireError{Code: protocol.CodeFailed, Message: fmt.Sprintf("node %s: ps: %v", node, err)}
	}
	for _, row := range rows.Sessions {
		if row.Name == name && row.Role == session.SessionRoleWorker && !row.Terminal {
			return r.checkProjectHost(place, row.Project, row.Dir)
		}
	}
	return nil
}

func (r *relay) checkProjectHost(host, name, dir string) *wireError {
	projects, err := project.Load(r.svc.opts.StateDir)
	if err != nil {
		return &wireError{Code: protocol.CodeFailed, Message: "could not read the projects", Hint: "run on this machine: op project ls"}
	}
	if refusal := projects.CheckHost(host, name, dir); refusal != nil {
		return &wireError{Code: protocol.CodeBadParams, Message: refusal.Error(), Hint: refusal.Hint()}
	}
	return nil
}

// peerWorkerMode reads node's worker mode from node.stats {}. An absent workers field means host.
func (r *relay) peerWorkerMode(conn *client.Conn, node string) (workers.Mode, *wireError) {
	var st struct {
		Workers string `json:"workers"`
	}
	if err := conn.Call(r.ctx, "node.stats", struct{}{}, &st); err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) {
			if perr.Code == protocol.CodeUnknownMethod {
				return workers.Host, nil
			}
			return "", &wireError{Code: perr.Code, Message: perr.Message, Hint: perr.Hint}
		}
		r.drop(node, conn)
		return "", &wireError{Code: protocol.CodeFailed, Message: fmt.Sprintf("node %s: %v", node, err)}
	}
	if m, err := workers.Valid(st.Workers); err == nil {
		return m, nil
	}
	return workers.Host, nil
}

func (r *relay) peerProjectStart(node, name string) (string, map[string]any, *wireError) {
	msg, hint := projectStartRefusal(&protocol.Error{Code: protocol.CodeNotFound}, name)
	conn, err := r.conn(hosts.Local)
	if err != nil {
		return "", nil, &wireError{Code: protocol.CodeFailed, Message: msg, Hint: hint}
	}
	var list session.ProjectLsResult
	if err := conn.Call(r.ctx, "project.ls", session.ProjectLsParams{}, &list); err != nil {
		return "", nil, &wireError{Code: protocol.CodeFailed, Message: msg, Hint: hint}
	}
	for _, p := range list.Projects {
		if p.Name != name {
			continue
		}
		peer, err := r.conn(node)
		if err != nil {
			return "", nil, &wireError{Code: protocol.CodeFailed, Message: fmt.Sprintf("reach node %s: %v", node, err), Hint: "check that " + node + " is online and reachable"}
		}
		peerMode, werr := r.peerWorkerMode(peer, node)
		if werr != nil {
			return "", nil, werr
		}
		mode := session.EffectiveWorkerMode(p.Workers, peerMode)
		frame, perr := session.PeerStartFrame(p, mode)
		if perr != nil {
			return "", nil, &wireError{Code: perr.Code, Message: perr.Message, Hint: perr.Hint}
		}
		if _, contained := frame["workers"]; !contained {
			if len(p.Bindings) > 0 {
				return "project.start", map[string]any{"name": name}, nil
			}
			return "start", frame, nil
		}
		if len(p.Bindings) > 0 && !r.ownerVerified {
			return "", nil, &wireError{Code: protocol.CodeForbidden, Message: "sign in with the passkey to use this project's secrets", Hint: "sign in with the passkey at /signin to act"}
		}
		source, hasSecrets := r.svc.source.(LaunchSecrets)
		if len(p.Bindings) > 0 {
			failed := &wireError{Code: protocol.CodeFailed, Message: "could not read the secrets of project " + name, Hint: "run on this machine: op project show " + name}
			if !hasSecrets {
				return "", nil, failed
			}
			secrets, err := source.ProjectSecrets(r.ctx, p)
			if err != nil {
				return "", nil, failed
			}
			frame["secrets"] = secrets
		}
		if werr, _ := r.attachWorkerJoinKey(node, frame); werr != nil {
			return "", nil, werr
		}
		return "start", frame, nil
	}
	return "", nil, &wireError{Code: protocol.CodeNotFound, Message: msg, Hint: hint}
}

// textSafeCodes are the node's error codes whose text cannot name a secret or a variable: they come
// from the connection and the caller's rights, not from a project's bindings. A failed project.start
// with any other code (bad_params, not_found and failed all reach projectSecrets and checkSecrets) is
// sent with the relay's own text.
var textSafeCodes = map[string]bool{
	protocol.CodeHelloRequired: true, protocol.CodeCallerOutdated: true, protocol.CodeCallerForbid: true,
	protocol.CodeForbidden: true, protocol.CodeLoginNeeded: true, protocol.CodeDuplicateID: true,
	protocol.CodeUnknownMethod: true, protocol.CodeBadFrame: true, protocol.CodeFrameTooLarge: true,
	protocol.CodeCancelled: true, protocol.CodeTimedOut: true,
	protocol.CodeWorkerLimit: true,
}

// secretCodes are the codes a resume of a project session can fail with while it binds the project's
// secrets again (resumeSecrets: loadProject, projectSecrets, checkSecrets). Other resume refusals
// (exists, session_running, a terminal session, a harness that ended) name no secret and keep the node's text.
var secretCodes = map[string]bool{protocol.CodeBadParams: true, protocol.CodeNotFound: true, protocol.CodeFailed: true}

var sessionNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// resumeRefusal is the text for a failed page resume. A resume of a project session can fail on a
// secret, and the node's text then names it. The session name is the frame's own; a name that fails
// the session name rule is left out.
func resumeRefusal(raw json.RawMessage) (msg, hint string) {
	var p struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(raw, &p)
	if !sessionNameRe.MatchString(p.Name) {
		return "could not resume the session", "run on that machine: op resume <session>"
	}
	return "could not resume " + p.Name, "run on that machine: op resume " + p.Name
}

var (
	gitHubPathRe = regexp.MustCompile(`^/[a-z0-9_.-]+/[a-z0-9_.-]+$`)
	adoRemoteRe  = regexp.MustCompile(`^(?i:https://(?:[^/@]*@)?dev\.azure\.com)/([^/?#{}]+/[^/?#{}]+)/_git/[^/?#]+/?$`)
)

// issueURL is the remote's issue address with {number} for the issue, or "" for an unknown host.
func issueURL(remote string) string {
	if path := gitHubPathRe.FindString(session.GitHubRepo(remote)); path != "" {
		return "https://github.com" + path + "/issues/{number}"
	}
	if m := adoRemoteRe.FindStringSubmatch(remote); m != nil {
		return "https://dev.azure.com/" + m[1] + "/_workitems/edit/{number}"
	}
	return ""
}

func (s *Service) chiefIssueURL() string {
	s.chiefIssuesOnce.Do(func() {
		dir, ok, err := chiefdir.Recorded(s.opts.StateDir)
		if err != nil || !ok {
			return
		}
		ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
		defer cancel()
		origin, err := projecthost.CheckoutOrigin(ctx, dir)
		if err == nil {
			s.chiefIssues = issueURL(origin)
		}
	})
	return s.chiefIssues
}

// pageProjects projects the page's fields from the node's records, with an empty list for an unreadable answer.
func pageProjects(res json.RawMessage, node, chiefIssueURL string) json.RawMessage {
	type entry struct {
		Name string `json:"name"`
		Dir  string `json:"dir"`
		Tool string `json:"tool"`
		Git  bool   `json:"git,omitempty"`
		// IssueURL holds {number} where the issue number goes.
		IssueURL string `json:"issue_url,omitempty"`
		// Isolation is kept only as "vm"; a standard project has no badge, so it adds no key.
		Isolation    string   `json:"isolation,omitempty"`
		Workers      string   `json:"workers,omitempty"`
		AllowedHosts []string `json:"allowed_hosts,omitempty"`
		Node         string   `json:"node,omitempty"`
	}
	var in struct {
		Projects []struct {
			entry
			Git *project.Git `json:"git"`
		} `json:"projects"`
	}
	_ = json.Unmarshal(res, &in)
	out := struct {
		Node          string  `json:"node,omitempty"`
		ChiefIssueURL string  `json:"chief_issue_url,omitempty"`
		Projects      []entry `json:"projects"`
	}{Node: node, ChiefIssueURL: chiefIssueURL, Projects: make([]entry, 0, len(in.Projects))}
	for _, p := range in.Projects {
		e := p.entry
		e.Git, e.IssueURL = p.Git != nil, ""
		if p.Git != nil {
			e.IssueURL = issueURL(p.Git.URL)
		}
		if e.Isolation != "vm" {
			e.Isolation = ""
		}
		switch e.Workers {
		case "host", "container", "vm":
		default:
			e.Workers = ""
		}
		out.Projects = append(out.Projects, e)
	}
	b, _ := json.Marshal(out)
	return b
}

// logAction logs a page action. A project start and a project create get their own lines,
// `page project.start <node> <project>` and `page project.put <node> <project>`: the node's refusal
// text can name a secret, so the line keeps the error code only.
func (r *relay) logAction(method, node, trace, projectName string, frame map[string]any, err error) {
	name := projectName
	switch {
	case projectName != "":
		method = "project.start"
	case method == "project.put":
		p, _ := frame["project"].(map[string]any)
		name, _ = p["name"].(string)
	default:
		r.svc.logAction(method, node, trace, err)
		return
	}
	e := telemetry.Entry{Time: time.Now(), Level: "info", Msg: "page " + method + " " + node + " " + name, Op: "page." + method, Status: "ok", Trace: trace}
	if err != nil {
		code := protocol.CodeFailed
		var perr *protocol.Error
		if errors.As(err, &perr) {
			code = perr.Code
		}
		e.Level, e.Status, e.Error = "warn", "error", code
	}
	_ = r.svc.opts.Logger.Log(e)
}

// usage asks this node for its shared reading. A follow answers again as an event each time a reading changes, so an idle page asks for nothing.
func (r *relay) usage(req request, follow bool) {
	conn, err := r.conn(hosts.Local)
	if err != nil {
		r.fail(req.ID, protocol.CodeFailed, fmt.Sprintf("reach node %s: %v", hosts.Local, err), "")
		return
	}
	res, err := r.callOrStream(conn, req.ID, telemetry.NewTrace(), "usage", map[string]bool{"follow": follow}, follow)
	if err != nil {
		r.failCall(req.ID, hosts.Local, conn, err, "read the usage", nil)
		return
	}
	if !follow && r.ctx.Err() == nil {
		r.reply(answer{ID: req.ID, Result: res})
	}
}

func (r *relay) listNodes(req request) {
	ctx, cancel := context.WithTimeout(r.ctx, nodesWait)
	defer cancel()
	nodes, err := r.svc.source.Nodes(ctx)
	if err != nil {
		r.fail(req.ID, protocol.CodeFailed, fmt.Sprintf("list the nodes: %v", err), "")
		return
	}
	if nodes == nil {
		nodes = []Node{}
	}
	r.reply(answer{ID: req.ID, Result: r.nodesAnswer(nodes)})
}

// nodesAnswer is the nodes result and each follow event: the list and this node's assistant project.
func (r *relay) nodesAnswer(nodes []Node) json.RawMessage {
	b, _ := json.Marshal(struct {
		Nodes            []Node `json:"nodes"`
		AssistantProject string `json:"assistant_project"`
	}{nodes, chiefdir.AssistantProject(r.svc.opts.StateDir)})
	return b
}

// nodesFollow reads the follow key of a nodes frame. Absent params or an absent key is false.
func nodesFollow(raw json.RawMessage) (bool, *wireError) {
	if len(raw) == 0 || string(raw) == "null" {
		return false, nil
	}
	var p struct {
		Follow json.RawMessage `json:"follow"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return false, &wireError{Code: protocol.CodeBadParams, Message: `nodes params are {"follow": true}`}
	}
	switch string(p.Follow) {
	case "", "null", "false":
		return false, nil
	case "true":
		return true, nil
	}
	return false, &wireError{Code: protocol.CodeBadParams, Message: "follow is true or false"}
}

// followNodes answers a nodes follow with events until the socket closes. One follow runs per socket.
func (r *relay) followNodes(req request) {
	r.mu.Lock()
	busy := r.following
	r.following = true
	r.mu.Unlock()
	if busy {
		r.fail(req.ID, protocol.CodeBadParams, "already following", "one nodes follow runs on a socket")
		return
	}
	defer func() {
		r.mu.Lock()
		r.following = false
		r.mu.Unlock()
	}()
	send := func(nodes []Node) error {
		r.reply(answer{ID: req.ID, Event: r.nodesAnswer(nodes)})
		for _, n := range nodes {
			if !n.Online {
				r.dropNode(n.Name)
			}
		}
		return r.ctx.Err()
	}
	if err := followNodes(r.ctx, r.svc.source, nodesEvery, nodesBackstop, send); err != nil && r.ctx.Err() == nil {
		r.fail(req.ID, protocol.CodeFailed, fmt.Sprintf("list the nodes: %v", err), "")
	}
}

// dropNode closes the cached connection to an offline node, so a hung connection to a dead peer
// cannot pass for a live one when the peer returns.
func (r *relay) dropNode(name string) {
	r.mu.Lock()
	c := r.conns[name]
	delete(r.conns, name)
	r.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

func (r *relay) conn(node string) (*client.Conn, error) {
	r.dialMu.Lock()
	defer r.dialMu.Unlock()
	r.mu.Lock()
	c := r.conns[node]
	r.mu.Unlock()
	if c != nil {
		return c, nil
	}
	ctx, cancel := context.WithTimeout(r.ctx, dialTimeout)
	defer cancel()
	c, err := r.svc.source.Dial(ctx, node)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.conns[node] = c
	r.mu.Unlock()
	return c, nil
}

func (r *relay) drop(node string, c *client.Conn) {
	r.mu.Lock()
	if r.conns[node] == c {
		delete(r.conns, node)
	}
	r.mu.Unlock()
	_ = c.Close()
}

func (r *relay) closeAll() {
	r.wg.Wait()
	r.mu.Lock()
	conns := r.conns
	r.conns = map[string]*client.Conn{}
	r.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

// terminalFrame routes a browser frame to its open terminal stream. A frame on an id that is not open is ignored,
// and so is a control kind outside take, release, detach, resize and unsize, and a resize that is not whole columns and rows.
func (r *relay) terminalFrame(req request) {
	r.mu.Lock()
	t := r.terms[string(req.ID)]
	r.mu.Unlock()
	if t == nil {
		return
	}
	switch req.Type {
	case protocol.TypeData:
		if len(req.Data) > 0 && len(req.Data) <= protocol.MaxDataBytes {
			_ = t.s.Data(req.Data)
		}
	case protocol.TypeControl:
		var c struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(req.Control, &c) != nil || !terminalControls[c.Kind] {
			return
		}
		if c.Kind == "resize" {
			cols, rows, ok := resizeDims(req.Control)
			if !ok {
				return
			}
			_ = t.s.Control(map[string]any{"kind": "resize", "cols": cols, "rows": rows})
			return
		}
		if c.Kind == "unsize" {
			_ = t.s.Control(map[string]string{"kind": "unsize"})
			return
		}
		if c.Kind == "take" && r.device != "" && !r.takeProved(req, t) {
			return
		}
		if c.Kind != "detach" {
			r.svc.logTerminalKey(c.Kind, t.node, t.trace)
		}
		_ = t.s.Control(map[string]string{"kind": c.Kind})
	case protocol.TypeEnd:
		_ = t.s.End()
	}
}

// newTakeChallenge gives a device socket's stream a fresh challenge and sends it; errMsg says why the last take failed.
func (r *relay) newTakeChallenge(id json.RawMessage, t *termStream, errMsg string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	ch := base64.RawURLEncoding.EncodeToString(b)
	r.mu.Lock()
	t.challenge = ch
	r.mu.Unlock()
	ev := map[string]string{"kind": "take_challenge", "challenge": ch}
	if errMsg != "" {
		ev["error"] = errMsg
	}
	raw, _ := json.Marshal(ev)
	r.reply(answer{ID: id, Event: raw})
}

// takeProved reports whether a device socket's take carries the device's approve-key signature over
// "op-app-take/1\n<challenge>". Right or wrong, the take spends the challenge and a fresh one is sent.
func (r *relay) takeProved(req request, t *termStream) bool {
	var c struct {
		Signature string `json:"signature"`
	}
	_ = json.Unmarshal(req.Control, &c)
	r.mu.Lock()
	ch := t.challenge
	r.mu.Unlock()
	var pub *ecdsa.PublicKey
	if pairs := r.svc.appPairs(); pairs != nil {
		pub = approveKey(pairs.AppApprovePub(r.device))
	}
	sig, err := base64.RawURLEncoding.DecodeString(c.Signature)
	msg := sha256.Sum256([]byte("op-app-take/1\n" + ch))
	ok := err == nil && pub != nil && ch != "" && ecdsa.VerifyASN1(pub, msg[:], sig)
	if !ok {
		_ = r.svc.opts.Logger.Log(telemetry.Entry{Time: time.Now(), Level: "warn", Op: "page.terminal.take", Status: "refused", Trace: t.trace,
			Msg: "page terminal take refused: app " + r.device + " on " + t.node + ": the signature does not verify"})
		r.newTakeChallenge(req.ID, t, "the take signature does not verify")
		return false
	}
	r.newTakeChallenge(req.ID, t, "")
	return true
}

// resizeDims reads the columns and rows of a resize control. Both must be JSON integers from 1 to 65535 and the
// control may carry no other key, so the node is only ever sent a frame the relay built.
func resizeDims(control json.RawMessage) (cols, rows int, ok bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(control, &m) != nil || len(m) != 3 {
		return 0, 0, false
	}
	dim := func(key string) (int, bool) {
		n, err := strconv.ParseInt(string(m[key]), 10, 32)
		return int(n), err == nil && n >= 1 && n <= 65535
	}
	cols, okC := dim("cols")
	rows, okR := dim("rows")
	return cols, rows, okC && okR
}

// runTerminal holds the request's in-flight slot until the stream ends, and relays the host's frames by id.
func (r *relay) runTerminal(req request, conn *client.Conn, node, trace string, params any) {
	key := string(req.ID)
	r.mu.Lock()
	_, dup := r.terms[key]
	r.mu.Unlock()
	if dup {
		r.fail(req.ID, protocol.CodeBadFrame, "that id is already open", "")
		return
	}
	s, err := conn.OpenBytes(r.ctx, req.Method, params)
	if err != nil {
		r.drop(node, conn)
		r.svc.logAction(req.Method, node, trace, err)
		r.fail(req.ID, protocol.CodeFailed, fmt.Sprintf("node %s: %v", node, err), "")
		return
	}
	t := &termStream{s: s, node: node, trace: trace}
	r.mu.Lock()
	r.terms[key] = t
	r.mu.Unlock()
	if r.device != "" {
		r.newTakeChallenge(req.ID, t, "")
	}
	defer func() {
		r.mu.Lock()
		delete(r.terms, key)
		r.mu.Unlock()
	}()
	for {
		select {
		case f, open := <-s.Frames():
			if !open {
				r.svc.logAction(req.Method, node, trace, errors.New("the node connection ended"))
				if r.ctx.Err() == nil {
					r.drop(node, conn)
					r.fail(req.ID, protocol.CodeFailed, fmt.Sprintf("node %s: the connection ended", node), "")
				}
				return
			}
			switch f.Type {
			case protocol.TypeData:
				r.reply(answer{ID: req.ID, Data: f.Data})
			case protocol.TypeControl:
				r.reply(answer{ID: req.ID, Event: f.Control})
			case protocol.TypeResponse:
				r.svc.logAction(req.Method, node, trace, nil)
				res := f.Result
				if len(res) == 0 {
					res = json.RawMessage("null")
				}
				r.reply(answer{ID: req.ID, Result: res})
				return
			case protocol.TypeError:
				var perr error = errors.New("error")
				if f.Error != nil {
					perr = f.Error
					r.fail(req.ID, f.Error.Code, f.Error.Message, f.Error.Hint)
				}
				r.svc.logAction(req.Method, node, trace, perr)
				return
			case protocol.TypeEnd:
				r.svc.logAction(req.Method, node, trace, nil)
				r.reply(answer{ID: req.ID, End: true})
				return
			}
		case <-r.ctx.Done():
			r.svc.logAction(req.Method, node, trace, errors.New("the page connection closed"))
			_ = s.End()
			return
		}
	}
}

// launchSecrets reads remote host bindings only after passkey admission. A folder start on
// local reads local's bindings with no passkey, as op start local does; a local resume reads
// them at the node. Project starts bind at the receiver.
func (r *relay) launchSecrets(method, node string) ([]session.Secret, *wireError) {
	source, ok := r.svc.source.(LaunchSecrets)
	if !ok || (method != "start" && method != "resume") || (node == hosts.Local && method != "start") {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
	defer cancel()
	failed := func() ([]session.Secret, *wireError) {
		return nil, &wireError{Code: protocol.CodeFailed, Message: "could not read the secrets bound to " + node, Hint: "run on this machine: op container show " + node}
	}
	if node == hosts.Local {
		secrets, err := source.BoundSecrets(ctx, node)
		if err != nil {
			return failed()
		}
		return secrets, nil
	}
	bound, err := source.HasBoundSecrets(ctx, node)
	if err != nil {
		return failed()
	}
	if !bound {
		return nil, nil
	}
	if !r.ownerVerified {
		return nil, &wireError{Code: protocol.CodeForbidden, Message: "sign in with the passkey to use this host's bound secrets", Hint: "sign in with the passkey at /signin to act"}
	}
	secrets, err := source.BoundSecrets(ctx, node)
	if err != nil {
		return failed()
	}
	return secrets, nil
}

// alwaysBuildParams are methods whose paramBuilder runs even when req.Params is empty or null.
var alwaysBuildParams = map[string]bool{
	"kill": true, "send": true, "stop": true, "slash": true, "topic.done": true, "topic.reopen": true,
}

// paramBuilders rebuild a relayed frame from the node's own params type, so a key outside it never
// reaches the node. A decode failure is the one the node would answer on the same input.
var paramBuilders = map[string]func(json.RawMessage) (any, *wireError){
	"send":           rebuild[session.SendParams]("send params must be an object of name, text, images, re and topic", ""),
	"stop":           rebuild[session.StopParams]("stop params must be an object of name", ""),
	"slash":          rebuild[session.SlashParams]("slash params must be an object of name, command, args and list", ""),
	"kill":           rebuildLenient[nameOnlyParams](), // deletes a session and nothing more: no worktree removal
	"topic.done":     rebuildLenient[idOnlyParams](),
	"topic.reopen":   rebuildLenient[idOnlyParams](),
	"answer":         rebuild[session.AnswerParams](`answer params are {"name", "id", "text", "dismiss"}`, ""),
	"cancel":         rebuild[session.CancelParams](`cancel params are {"name", "wait"}`, ""),
	"clear":          rebuild[session.ClearParams](`clear params are {"name"}`, ""),
	"rename":         rebuild[session.RenameParams](`rename params are {"title", "name"}`, ""),
	"image":          rebuild[session.ImageGetParams](`image params are {"name", "id"}`, ""),
	"asset":          rebuild[session.AssetParams](`asset params are {"name", "id", "download"}`, ""),
	"transcript":     rebuild[session.TranscriptParams](`transcript params are {"name", "after", "before", "limit", "call", "raw", "fold_subagents", "parent"}`, ""),
	"topic.log":      rebuild[session.TopicLogParams](`topic.log params are {"id", "after", "limit"}`, ""),
	"topic.summary":  rebuild[session.TopicSummaryParams](`topic.summary params are {"id", "redo"}`, ""),
	"events":         rebuild[protocol.EventsParams](`events params are {"since", "follow"}`, ""),
	"ps":             rebuildLenient[session.PsParams](), // the node ignores a params decode error for ps
	"changes":        changesParams,
	"service.submit": rebuild[service.SubmitParams](`service.submit params are {"interface", "type", "size", "out", "params", "data"}`, ""),
	"service.put":    rebuild[service.PutParams](`service.put params are {"job", "offset", "data"}`, ""),
	"service.result": rebuild[service.ResultParams](`service.result params are {"job", "wait_s", "after", "offset"}`, ""),
	"service.cancel": rebuild[service.CancelParams](`service.cancel params are {"job"}`, ""),
	"schedule.ls":    rebuild[scheduleLsParams](`schedule.ls params are {"name"?}`, ""),
	"schedule.rm":    rebuild[nameOnlyParams](`schedule.rm params are {"name"}`, ""),
	"approve":        rebuild[approveParams](`approve params are {"id":"a-…","kind":"yes"|"no"}`, "run: op owner approve"),
}

type nameOnlyParams struct {
	Name string `json:"name"`
}

type scheduleLsParams struct {
	Name string `json:"name,omitempty"`
}

type idOnlyParams struct {
	ID string `json:"id"`
}

// approveParams is the shape the node's approve handler reads.
type approveParams struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

// approveGrant answers a yes to a pending release-grant ask from a direct-admitted human device's socket: the
// device approves the grant in place of the passkey the app's web view cannot use. It reports false, having
// answered nothing, for any other frame, which then goes to the node as usual.
func (r *relay) approveGrant(req request, trace string) bool {
	var p approveParams
	answerer, _ := r.svc.opts.Passkeys.(AskAnswerer)
	if json.Unmarshal(req.Params, &p) != nil || p.Kind != "yes" || p.ID == "" || answerer == nil {
		return false
	}
	ok, err := answerer.ApproveGrantAsk(p.ID, r.human)
	if !ok {
		return false
	}
	r.logAction(req.Method, hosts.Local, trace, "", nil, err)
	if err != nil {
		r.fail(req.ID, protocol.CodeFailed, err.Error(), "")
		return true
	}
	b, _ := json.Marshal(map[string]string{"id": p.ID, "answer": "yes"})
	r.reply(answer{ID: req.ID, Result: b})
	return true
}

func rebuildLenient[T any]() func(json.RawMessage) (any, *wireError) {
	return func(raw json.RawMessage) (any, *wireError) {
		var p T
		_ = json.Unmarshal(raw, &p)
		return p, nil
	}
}

// changesParams passes an object and refuses anything else, as the node does; the node reads no key.
func changesParams(raw json.RawMessage) (any, *wireError) {
	var p struct{}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &wireError{Code: protocol.CodeBadParams, Message: "changes params are {}"}
	}
	return map[string]any{}, nil
}

func rebuild[T any](msg, hint string) func(json.RawMessage) (any, *wireError) {
	return func(raw json.RawMessage) (any, *wireError) {
		var p T
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &wireError{Code: protocol.CodeBadParams, Message: msg, Hint: hint}
		}
		return p, nil
	}
}

var frameChecks = map[string]func(json.RawMessage) (map[string]any, *wireError){
	"start": startFrame, "project.put": projectPutFrame, "topic.new": topicNewFrame,
}

func projectStartRefusal(err *protocol.Error, name string) (string, string) {
	// Only fixed messages are safe to show. Other failures can name a project's bindings.
	if err.Code == protocol.CodeFailed {
		switch err.Message {
		case "this node does not offer container isolation",
			"this node does not offer vm isolation",
			"this node has no isolation record",
			"--config is not available for a worker in a container yet":
			return err.Message, "run: op project set " + name + " --workers host"
		}
	}
	return "could not start project " + name, "run on that machine: op project show " + name
}

func decodeAllowedKeys(raw json.RawMessage, shape string, unknown func(string) string, bad func(string) *wireError, allowed ...string) (map[string]json.RawMessage, *wireError) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil, bad(shape)
	}
	for k := range m {
		if !slices.Contains(allowed, k) {
			return nil, bad(unknown(k))
		}
	}
	return m, nil
}

// startFrame checks a page start frame and builds the object sent to the node. A browser may name
// a project, or a folder and a tool, nothing else; the node gets a fresh object, never the browser's.
// A project start answers {"name"} for the relay to resolve.
func startFrame(raw json.RawMessage) (map[string]any, *wireError) {
	bad := func(msg string) *wireError {
		return &wireError{Code: protocol.CodeBadParams, Message: msg, Hint: "op start <node> <tool> --dir <dir> takes the rest"}
	}
	notOne := func(k string) string {
		return fmt.Sprintf("start from the page takes only project, or dir and tool.name and tool.config; %q is not one", k)
	}
	const shape = `start params from the page are {"project"} or {"dir", "tool": {"name", "config"}}`
	top, werr := decodeAllowedKeys(raw, shape, notOne, bad, "dir", "tool", "project")
	if werr != nil {
		return nil, werr
	}
	if _, ok := top["project"]; ok {
		if len(top) != 1 {
			return nil, bad("start from the page takes a project, or a dir and a tool, not both")
		}
		var name string
		if json.Unmarshal(top["project"], &name) != nil {
			return nil, bad(shape)
		}
		if err := project.ValidName(name); err != nil {
			return nil, bad(err.Error())
		}
		return map[string]any{"name": name}, nil
	}
	tool, werr := decodeAllowedKeys(top["tool"], shape, func(k string) string { return notOne("tool." + k) }, bad, "name", "config")
	if werr != nil {
		return nil, werr
	}
	var dir, name string
	if json.Unmarshal(top["dir"], &dir) != nil || json.Unmarshal(tool["name"], &name) != nil || dir == "" || name == "" {
		return nil, bad(shape)
	}
	out := map[string]any{"name": name}
	if raw, ok := tool["config"]; ok {
		var config string
		if json.Unmarshal(raw, &config) != nil {
			return nil, bad(shape)
		}
		if err := session.ValidName(config); err != nil {
			return nil, bad(fmt.Sprintf("tool.config %q: %v", config, err))
		}
		out["config"] = config
	}
	return map[string]any{"dir": dir, "tool": out}, nil
}

func topicNewFrame(raw json.RawMessage) (map[string]any, *wireError) {
	bad := func(msg string) *wireError {
		return &wireError{Code: protocol.CodeBadParams, Message: msg}
	}
	notOne := func(k string) string {
		return fmt.Sprintf("topic.new from the page takes only title, lead, brief, quote, workflow and issue; %q is not one", k)
	}
	const shape = `topic.new params from the page are {"title": "<title>", "lead": true, "brief": "<text>"}`
	top, werr := decodeAllowedKeys(raw, shape, notOne, bad, "title", "lead", "brief", "quote", "workflow", "issue")
	if werr != nil {
		return nil, werr
	}
	var title string
	var lead bool
	if json.Unmarshal(top["title"], &title) != nil || (top["lead"] != nil && json.Unmarshal(top["lead"], &lead) != nil) {
		return nil, bad(shape)
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, bad("topic.new title must not be empty")
	}
	var workflow string
	var issue int
	if (top["workflow"] != nil && json.Unmarshal(top["workflow"], &workflow) != nil) || (top["issue"] != nil && json.Unmarshal(top["issue"], &issue) != nil) {
		return nil, bad(shape)
	}
	_, hasWorkflow := top["workflow"]
	_, hasIssue := top["issue"]
	var brief string
	_, hasBrief := top["brief"]
	if hasBrief && json.Unmarshal(top["brief"], &brief) != nil {
		return nil, bad(shape)
	}
	if hasBrief && (hasWorkflow || hasIssue) {
		return nil, bad("--brief and --workflow give the first message twice; use one")
	}
	if hasBrief && (len(brief) == 0 || len(brief) > 65536 || !utf8.ValidString(brief)) {
		return nil, bad("brief must be valid UTF-8 of 1 to 65536 bytes")
	}
	if hasWorkflow != hasIssue {
		return nil, bad("--workflow and --issue must be given together")
	}
	if hasWorkflow && workflow == "" {
		return nil, bad("workflow must be a name of 1 to 64 letters, digits, underscores or hyphens")
	}
	if hasIssue && issue <= 0 {
		return nil, bad("issue must be a positive integer")
	}
	if err := session.ValidateTopicBrief(workflow, issue); err != nil {
		return nil, bad(err.Error())
	}
	out := map[string]any{"title": title, "lead": true}
	if hasWorkflow {
		out["workflow"], out["issue"] = workflow, issue
	}
	if hasBrief {
		out["brief"] = brief
	}
	if raw, ok := top["quote"]; ok {
		q, werr := quoteFrame(raw, bad)
		if werr != nil {
			return nil, werr
		}
		out["quote"] = q
	}
	return out, nil
}

// quoteFrame checks only the shape of a page topic.new quote; the node checks the rest.
func quoteFrame(raw json.RawMessage, bad func(string) *wireError) (map[string]any, *wireError) {
	const shape = `topic.new quote from the page is {"post": "<id>", "n": <row>, "text": "<text>"}`
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || len(m) != 3 || m["post"] == nil || m["n"] == nil || m["text"] == nil {
		return nil, bad(shape)
	}
	var post, text string
	var n int
	if json.Unmarshal(m["post"], &post) != nil || json.Unmarshal(m["n"], &n) != nil || json.Unmarshal(m["text"], &text) != nil {
		return nil, bad(shape)
	}
	return map[string]any{"post": post, "n": n, "text": text}, nil
}

// projectPutFrame checks a page project.put frame and builds the object sent to the node: a create
// of a project with a name, a folder and a tool, no bindings. The node gets a fresh object, never the
// browser's. Create only, because a put without create replaces the record and would drop its bindings.
func projectPutFrame(raw json.RawMessage) (map[string]any, *wireError) {
	bad := func(msg string) *wireError {
		return &wireError{Code: protocol.CodeBadParams, Message: msg, Hint: "op project create <name> --dir <dir> --tool <tool> takes the rest"}
	}
	notOne := func(k string) string {
		return fmt.Sprintf("project.put from the page takes only project and create; %q is not one", k)
	}
	const shape = `project.put params from the page are {"project": {"name", "dir", "tool"}, "create": true}`
	top, werr := decodeAllowedKeys(raw, shape, notOne, bad, "project", "create")
	if werr != nil {
		return nil, werr
	}
	if string(top["create"]) != "true" {
		return nil, bad("project.put from the page only creates: create must be true")
	}
	fields, werr := decodeAllowedKeys(top["project"], shape, func(k string) string { return notOne("project." + k) }, bad, "name", "dir", "tool")
	if werr != nil {
		return nil, werr
	}
	var name, dir, tool string
	if json.Unmarshal(fields["name"], &name) != nil || json.Unmarshal(fields["dir"], &dir) != nil || json.Unmarshal(fields["tool"], &tool) != nil {
		return nil, bad(shape)
	}
	if err := project.Validate(project.Project{Name: name, Scope: project.ScopeLocal, Node: hosts.Local, Dir: dir, Tool: tool}); err != nil {
		return nil, bad(err.Error())
	}
	return map[string]any{"project": map[string]any{"name": name, "scope": project.ScopeLocal, "node": hosts.Local, "dir": dir, "tool": tool}, "create": true}, nil
}

func selfNodeName(stateDir string) string {
	if cfg, joined, err := mesh.LoadConfig(stateDir); err == nil && joined && cfg.Name != "" {
		return cfg.Name
	}
	return hosts.Local
}
