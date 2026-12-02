package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

type ProjectLsParams struct{}

type ProjectLsResult struct {
	Projects []project.Project `json:"projects"` // names only; never a value
}

type ProjectPutParams struct {
	Project project.Project `json:"project"`
	Create  bool            `json:"create,omitempty"`
}

type ProjectPutResult struct {
	Updated  bool     `json:"updated"`
	Warnings []string `json:"warnings,omitempty"` // tool not recorded
	Note     string   `json:"note,omitempty"`
}

type ProjectRmParams struct {
	Name string `json:"name"`
}

type ProjectRmResult struct {
	Removed bool `json:"removed"`
}

func projectErr(err error) error {
	switch {
	case errors.Is(err, project.ErrInvalid):
		return badParams("%v", err)
	case errors.Is(err, project.ErrExists):
		return &protocol.Error{Code: protocol.CodeExists, Message: err.Error(), Hint: "change it with: op project set"}
	case errors.Is(err, project.ErrNotFound):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error(), Hint: "run: op project ls"}
	}
	var managed *chiefpin.ManagedError
	if errors.As(err, &managed) {
		return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "run it on " + managed.Chief}
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "check the disk and the permissions of the node's state folder"}
}

func (m *Manager) projectLs(_ context.Context, req serve.Request) (any, error) {
	f, err := project.Load(filepath.Dir(m.root))
	if err != nil {
		return nil, projectErr(err)
	}
	return ProjectLsResult{Projects: f.Projects}, nil
}

func (m *Manager) projectPut(_ context.Context, req serve.Request) (any, error) {
	var p ProjectPutParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, badParams(`project.put params are {"project": {"name", "dir", "tool", "bindings"}, "create"}`)
	}
	state := filepath.Dir(m.root)
	via := m.viaChief(req)
	var updated bool
	var err error
	if via {
		updated, err = project.OverlayPut(p.Project, p.Create)
	} else {
		updated, err = project.Put(state, p.Project, p.Create)
	}
	if err != nil {
		return nil, projectErr(err)
	}
	res := ProjectPutResult{Updated: updated}
	if via {
		res.Note = m.noted(req, "project.put")
	}
	if file, err := hosts.Load(state); err == nil {
		var rec hosts.Tool
		recorded := false
		if h, ok := file.Find(hosts.Local); ok {
			for _, t := range h.Tools {
				if t.Name == p.Project.Tool {
					rec, recorded = t, true
				}
			}
		}
		if !recorded {
			res.Warnings = append(res.Warnings, fmt.Sprintf("tool %q is not recorded on this node; run: op tool add local %s", p.Project.Tool, p.Project.Tool))
		} else if p.Project.Config != "" {
			if _, err := rec.Config(p.Project.Config); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("tool %q has no configuration %q on this node; run: op tool ls local", p.Project.Tool, p.Project.Config))
			}
		}
	}
	return res, nil
}

func (m *Manager) projectRm(_ context.Context, req serve.Request) (any, error) {
	var p ProjectRmParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`project.rm params are {"name": "<project>"}`)
	}
	if m.viaChief(req) {
		if err := project.OverlayRemove(p.Name); err != nil {
			return nil, projectErr(err)
		}
		m.noted(req, "project.rm")
		return ProjectRmResult{Removed: true}, nil
	}
	if err := project.Remove(filepath.Dir(m.root), p.Name); err != nil {
		return nil, projectErr(err)
	}
	return ProjectRmResult{Removed: true}, nil
}
