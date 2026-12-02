package engine

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"

	"barelyworkingcode/operator/internal/container"
)

// SystemDiskHeld measures every container, volume and image the engine holds with one `system df -v`.
func (r *Engine) SystemDiskHeld(ctx context.Context) (container.DiskHeld, error) {
	out, err := r.Run(ctx, "system df", "system", "df", "-v", "--format", "json")
	if err != nil {
		return container.DiskHeld{}, err
	}
	var raw struct {
		Images []struct {
			ID         string `json:"ID"`
			UniqueSize string `json:"UniqueSize"`
		} `json:"Images"`
		Containers []struct {
			Names string `json:"Names"`
			Size  string `json:"Size"`
		} `json:"Containers"`
		Volumes []struct {
			Name string `json:"Name"`
			Size string `json:"Size"`
		} `json:"Volumes"`
	}
	if err := r.decode("system df", out, &raw); err != nil {
		return container.DiskHeld{}, err
	}
	held := container.DiskHeld{Containers: map[string]int64{}, Volumes: map[string]int64{}, Images: map[string]int64{}}
	for _, im := range raw.Images {
		n, err := r.size(im.UniqueSize)
		if err != nil {
			return container.DiskHeld{}, err
		}
		held.Images[im.ID] = n
	}
	for _, c := range raw.Containers {
		n, err := r.size(c.Size)
		if err != nil {
			return container.DiskHeld{}, err
		}
		held.Containers[canonicalName(c.Names)] = n
	}
	for _, v := range raw.Volumes {
		n, err := r.size(v.Size)
		if err != nil {
			return container.DiskHeld{}, err
		}
		held.Volumes[v.Name] = n
	}
	return held, nil
}

// canonicalName is the container's own name from a `Names` cell, which also lists the links that name it as `other/alias`, in no fixed order; only a link has a slash.
func canonicalName(names string) string {
	for _, n := range strings.Split(names, ",") {
		if n = strings.TrimPrefix(n, "/"); !strings.Contains(n, "/") {
			return n
		}
	}
	return ""
}

func (r *Engine) size(text string) (int64, error) {
	n, err := parseSize(text)
	if err != nil {
		return 0, &Error{prog: r.Prog, Op: "system df", Msg: err.Error()}
	}
	if n < 0 {
		return 0, &Error{prog: r.Prog, Op: "system df", Msg: "the engine could not measure " + strings.TrimSpace(text)}
	}
	return n, nil
}

var sizeUnits = map[string]float64{"B": 1, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12, "PB": 1e15}

// parseSize reads the first token of a size docker prints in decimal units ("1.234GB", "0B",
// "12.5MB (virtual 1.3GB)"); "N/A" and an empty text are 0.
func parseSize(text string) (int64, error) {
	f := strings.Fields(text)
	if len(f) == 0 || f[0] == "N/A" {
		return 0, nil
	}
	tok := f[0]
	i := len(strings.TrimRightFunc(tok, unicode.IsLetter))
	num, err := strconv.ParseFloat(tok[:i], 64)
	unit, ok := sizeUnits[strings.ToUpper(tok[i:])]
	if err != nil || !ok {
		return 0, fmt.Errorf("cannot read the size %q", tok)
	}
	return int64(math.Round(num * unit)), nil
}
