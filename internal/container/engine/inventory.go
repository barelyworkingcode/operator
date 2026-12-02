package engine

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/container"
)

var _ container.Inventory = (*Engine)(nil)

func (r *Engine) decode(op string, out []byte, into any) error {
	if err := json.Unmarshal(out, into); err != nil {
		return &Error{prog: r.Prog, Op: op, Msg: "cannot read " + r.jsonReporter() + " JSON: " + err.Error()}
	}
	return nil
}

// Containers lists the containers that carry the label key, or every container for "".
func (r *Engine) Containers(ctx context.Context, label string) ([]container.Held, error) {
	args := []string{"container", "ls", "--all", "--no-trunc", "--format", "{{.ID}}"}
	if label != "" {
		args = append(args, "--filter", "label="+label)
	}
	out, err := r.Run(ctx, "container ls", args...)
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(out))
	if len(ids) == 0 {
		return nil, nil
	}
	out, err = r.Run(ctx, "inspect", append([]string{"inspect", "--type", "container", "--"}, ids...)...)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Name   string `json:"Name"`
		Config struct {
			Image  string            `json:"Image"`
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
		State struct {
			Status     string `json:"Status"`
			FinishedAt string `json:"FinishedAt"`
		} `json:"State"`
		Mounts []struct {
			Name string `json:"Name"`
		} `json:"Mounts"`
	}
	if err := r.decode("inspect", out, &raw); err != nil {
		return nil, err
	}
	held := make([]container.Held, 0, len(raw))
	for _, c := range raw {
		h := container.Held{
			Name: strings.TrimPrefix(c.Name, "/"), Image: c.Config.Image, State: c.State.Status,
			Labels: c.Config.Labels,
		}
		h.FinishedAt, _ = time.Parse(time.RFC3339Nano, c.State.FinishedAt)
		for _, m := range c.Mounts {
			if m.Name != "" {
				h.Mounts = append(h.Mounts, m.Name)
			}
		}
		held = append(held, h)
	}
	return held, nil
}

func (r *Engine) Volumes(ctx context.Context) ([]container.HeldVolume, error) {
	out, err := r.Run(ctx, "volume ls", "volume", "ls", "--quiet")
	if err != nil {
		return nil, err
	}
	names := strings.Fields(string(out))
	if len(names) == 0 {
		return nil, nil
	}
	out, err = r.Run(ctx, "volume inspect", append([]string{"volume", "inspect", "--"}, names...)...)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Name      string            `json:"Name"`
		Labels    map[string]string `json:"Labels"`
		CreatedAt string            `json:"CreatedAt"`
	}
	if err := r.decode("volume inspect", out, &raw); err != nil {
		return nil, err
	}
	held := make([]container.HeldVolume, 0, len(raw))
	for _, v := range raw {
		h := container.HeldVolume{Name: v.Name, Labels: v.Labels}
		h.CreatedAt, _ = time.Parse(time.RFC3339Nano, v.CreatedAt)
		held = append(held, h)
	}
	return held, nil
}

func (r *Engine) Images(ctx context.Context) ([]container.HeldImage, error) {
	out, err := r.Run(ctx, "image ls", "image", "ls", "--all", "--no-trunc", "--quiet")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var ids []string
	for _, id := range strings.Fields(string(out)) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	out, err = r.Run(ctx, "image inspect", append([]string{"image", "inspect", "--"}, ids...)...)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID       string   `json:"Id"`
		RepoTags []string `json:"RepoTags"`
		Config   struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := r.decode("image inspect", out, &raw); err != nil {
		return nil, err
	}
	held := make([]container.HeldImage, 0, len(raw))
	for _, im := range raw {
		h := container.HeldImage{ID: im.ID, Labels: im.Config.Labels}
		for _, tag := range im.RepoTags {
			if r.Prog == "podman" {
				tag = strings.TrimPrefix(tag, "localhost/")
			}
			h.Refs = append(h.Refs, tag)
		}
		held = append(held, h)
	}
	return held, nil
}

func (r *Engine) RemoveImageID(ctx context.Context, id string) error {
	_, err := r.Run(ctx, "image rm", "image", "rm", "--", id)
	return err
}
