package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

type ProjectPlanParams struct {
	Name string `json:"name"`
}

type ProjectPlanResult struct {
	Project project.Project `json:"project"`
	Dir     string          `json:"dir"` // absolute, an existing folder, symlinks resolved, past the folder guard
}

// projectPlan gives the CLI of the machine that holds a project what it needs to launch the project
// in a container: the record and the folder the container may mount. It starts nothing and reads no
// secret. A tailnet caller is refused: a container project starts on the machine that holds it.
func (m *Manager) projectPlan(_ context.Context, req serve.Request) (any, error) {
	if req.Caller.Carrier == protocol.CarrierTailnet {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "a container project starts on the machine that holds it", Hint: "run on that machine: op project launch " + planName(req.Params)}
	}
	var q ProjectPlanParams
	if err := json.Unmarshal(req.Params, &q); err != nil {
		return nil, badParams(`project.plan params are {"name": "<project>"}`)
	}
	if q.Name == "" || q.Name == project.Default {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "the default project is not launched", Hint: defaultLaunchHint}
	}
	proj, err := m.loadProject(q.Name)
	if err != nil {
		return nil, err
	}
	resolved, err := m.resolveProjectDir(proj)
	if err != nil {
		return nil, err
	}
	return ProjectPlanResult{Project: proj, Dir: resolved}, nil
}

// expandProjectDir is the project's dir with the node's home folder expanded, and that home folder.
func expandProjectDir(proj project.Project) (home, dir string, err error) {
	home, err = os.UserHomeDir()
	if err != nil {
		return "", "", &protocol.Error{Code: protocol.CodeFailed, Message: "cannot find the node's home folder: " + err.Error(), Hint: "give the project an absolute --dir"}
	}
	dir, err = project.ExpandDir(home, proj.Dir)
	if err != nil {
		return "", "", &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("project %q dir %q: %v", proj.Name, proj.Dir, err), Hint: "run: op project set " + proj.Name + " --dir <dir>"}
	}
	return home, dir, nil
}

func (m *Manager) resolveProjectDir(proj project.Project) (string, error) {
	home, dir, err := expandProjectDir(proj)
	if err != nil {
		return "", err
	}
	resolved, err := projecthost.CheckDir(home, filepath.Dir(m.root), dir)
	if err != nil {
		var de *projecthost.DirError
		if errors.As(err, &de) && de.Missing {
			return "", &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error(), Hint: "run: op project set " + proj.Name + " --dir <dir>"}
		}
		return "", &protocol.Error{Code: protocol.CodeBadParams, Message: err.Error(), Hint: "run: op project set " + proj.Name + " --dir <dir>"}
	}
	return resolved, nil
}

// planName reads the project name from params for a hint; a bad body gives a placeholder.
func planName(raw json.RawMessage) string {
	var q ProjectPlanParams
	if json.Unmarshal(raw, &q) != nil || q.Name == "" {
		return "<name>"
	}
	return q.Name
}
