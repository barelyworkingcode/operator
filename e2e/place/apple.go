package place

import (
	"context"
	"encoding/json"
)

// Apple runs boxes on Apple's `container` CLI.
type Apple struct{}

var appleBase = []string{"container"}

func (Apple) Name() string { return "apple" }

func (Apple) EnsureImage(ctx context.Context, browser, chromium bool) (string, error) {
	return ensureImage(ctx, appleBase, []string{"build"}, browser, chromium)
}

func (Apple) Up(ctx context.Context, s Spec) (Box, error) {
	tag, err := (Apple{}).EnsureImage(ctx, s.Browser, s.Chromium)
	if err != nil {
		return nil, err
	}
	name := "optest-" + s.RunID
	a := runArgs(s, name)
	if s.Browser {
		a = append(a, "--memory", "4g")
	}
	a = append(a, tag, "sleep", "infinity")
	if _, err := run(ctx, appleBase, a...); err != nil {
		return nil, err
	}
	return &cliBox{base: appleBase, id: name, del: []string{"delete", "--force"}}, nil
}

// Prune: `container ls` has no --filter, so the labels are read from its JSON.
func (Apple) Prune(ctx context.Context, runID string) (int, error) {
	out, err := run(ctx, appleBase, "ls", "-a", "--format", "json")
	if err != nil {
		return 0, err
	}
	var cs []struct {
		Configuration struct {
			ID     string            `json:"id"`
			Labels map[string]string `json:"labels"`
		} `json:"configuration"`
	}
	if err := json.Unmarshal([]byte(out), &cs); err != nil {
		return 0, err
	}
	var ids []string
	for _, c := range cs {
		if v, ok := c.Configuration.Labels["optest.run"]; ok && (runID == "" || v == runID) {
			ids = append(ids, c.Configuration.ID)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if _, err := run(ctx, appleBase, append([]string{"delete", "--force"}, ids...)...); err != nil {
		return 0, err
	}
	return len(ids), nil
}
