package session

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/topic"
)

// peerProjectStarter is the node boundary of a direct project worker on the project's pinned peer; mesh.Service implements it.
type peerProjectStarter interface {
	StartPeerProject(ctx context.Context, host string, p ProjectStartParams) (ProjectStartResult, error)
}

// atProject reads a brief that opens with "@<project>" followed by white space or its end, for a project this node
// holds. It answers the project and the brief without the token and the white space after it.
func (m *Manager) atProject(brief string) (project.Project, string, bool) {
	if !strings.HasPrefix(brief, "@") {
		return project.Project{}, "", false
	}
	rest := brief[1:]
	end := strings.IndexFunc(rest, unicode.IsSpace)
	if end < 0 {
		end = len(rest)
	}
	name := rest[:end]
	if project.ValidName(name) != nil {
		return project.Project{}, "", false
	}
	file, err := project.Load(filepath.Dir(m.root))
	if err != nil {
		return project.Project{}, "", false
	}
	proj, found := file.Find(name)
	if !found {
		return project.Project{}, "", false
	}
	return proj, strings.TrimLeftFunc(rest[end:], unicode.IsSpace), true
}

// onThisNode is true for a project pinned to this node, or to no node.
func (m *Manager) onThisNode(proj project.Project) bool {
	return proj.Node == "" || proj.Node == hosts.Local || proj.Node == m.nodeName()
}

// runsDirect is true for a project whose post goes straight to its own worker: one node, no container host.
func runsDirect(proj project.Project) bool {
	return proj.Scope != project.ScopeGlobal && proj.Host == ""
}

// openDirect makes a topic for the project and starts the project's worker on its node with message as its first
// message; the worker is the topic's lead. A start that fails closes the topic and is the answer.
func (m *Manager) openDirect(ctx context.Context, s *topic.Store, req serve.Request, title string, proj project.Project, message string) (topic.Record, error) {
	projectDir := ""
	local := m.onThisNode(proj)
	var starter peerProjectStarter
	if local {
		dir, err := m.resolveProjectDir(proj)
		if err != nil {
			return topic.Record{}, err
		}
		projectDir = dir
	} else {
		m.notices.mu.Lock()
		starter, _ = m.notices.peers.(peerProjectStarter)
		m.notices.mu.Unlock()
		if starter == nil {
			return topic.Record{}, &protocol.Error{Code: protocol.CodeFailed,
				Message: fmt.Sprintf("node %s cannot be reached: this node joined no tailnet", proj.Node),
				Hint:    fmt.Sprintf("run: op project launch %s/%s", proj.Node, proj.Name)}
		}
	}
	rec, _, err := s.New(title, "")
	if err != nil {
		return topic.Record{}, topicFailed(err)
	}
	q := ProjectStartParams{Name: proj.Name, Message: message}
	lead := ""
	if local {
		var res any
		if res, err = m.startProject(ctx, req, q); err == nil {
			if r, ok := res.(ProjectStartResult); ok {
				lead = r.Name
			} else {
				err = &protocol.Error{Code: protocol.CodeFailed, Message: "project " + proj.Name + " started no session"}
			}
		}
	} else {
		var res ProjectStartResult
		res, err = starter.StartPeerProject(ctx, proj.Node, q)
		lead = proj.Node + "/" + res.Name
	}
	if err == nil {
		rec, err = s.Update(rec.ID, func(r *topic.Record) { r.Project, r.ProjectDir, r.Lead = proj.Name, projectDir, lead })
		if err != nil {
			err = topicFailed(err)
		}
	}
	if err != nil {
		if _, cerr := m.closeTopic(ctx, rec.ID, "lead failed", false); cerr != nil {
			m.log("", "topic.done", "error", "cannot close topic "+rec.ID+" after its worker failed", req.Trace, cerr)
		}
		return topic.Record{}, err
	}
	m.log("", "topic.new", "info", fmt.Sprintf("topic %s opened with the worker %s of project %s", rec.ID, lead, proj.Name), req.Trace, nil)
	return rec, nil
}

// workerLeads is true for a project worker that leads topic id. It stays unbound, so its own chief alias reaches the root
// chief and not itself.
func (m *Manager) workerLeads(rec *Record, id string) bool {
	s, on := m.topics()
	if !on || isChiefRecord(rec) {
		return false
	}
	t, err := s.Get(id)
	return err == nil && t.Lead == rec.Name()
}
