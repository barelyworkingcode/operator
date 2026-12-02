package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// zeroTime is what docker reports for a time that has not happened yet.
const zeroTime = "0001-01-01T00:00:00Z"

type image struct {
	ID       string            `json:"id"`
	RepoTags []string          `json:"repo_tags"`
	Created  string            `json:"created"`
	Labels   map[string]string `json:"labels"`
}

type mount struct {
	Type, Name, Source, Destination string
	RW                              bool
}

type ctr struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Image      string            `json:"image"`
	ImageID    string            `json:"image_id"`
	Argv       []string          `json:"argv"`
	Cmd        []string          `json:"cmd"`
	Env        []string          `json:"env"`
	Labels     map[string]string `json:"labels"`
	Mounts     []mount           `json:"mounts"`
	Files      map[string]string `json:"files"` // path to SHA-256 of what op wrote there
	NanoCPUs   int64             `json:"nano_cpus"`
	Memory     int64             `json:"memory"`
	Status     string            `json:"status"`
	Created    string            `json:"created"`
	StartedAt  string            `json:"started_at"`
	FinishedAt string            `json:"finished_at"`
}

type volume struct {
	Name      string            `json:"name"`
	Labels    map[string]string `json:"labels"`
	CreatedAt string            `json:"created_at"`
}

type state struct {
	Images     []*image  `json:"images"`
	Containers []*ctr    `json:"containers"`
	Volumes    []*volume `json:"volumes"`
}

// engineDir follows fx.Root: OPTEST_ROOT, else /t.
func engineDir() string {
	root := os.Getenv("OPTEST_ROOT")
	if root == "" {
		root = "/t"
	}
	return filepath.Join(root, "engine")
}

// lockState takes the run-wide lock. Every op process of a run calls the fake, so state and log change under it only.
func lockState(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func loadState(dir string) (*state, error) {
	s := &state{}
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	return s, json.Unmarshal(b, s)
}

func saveState(dir string, s *state) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "state.json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "state.json"))
}

// logCall appends one line to calls.jsonl. by is the caller's program: the base name of /proc/<ppid>/exe.
func logCall(dir, bin string, args []string) error {
	by := "?"
	if exe, err := os.Readlink("/proc/" + strconv.Itoa(os.Getppid()) + "/exe"); err == nil {
		by = filepath.Base(exe)
	}
	line, err := json.Marshal(struct {
		Bin  string   `json:"bin"`
		Args []string `json:"args"`
		By   string   `json:"by"`
	}{bin, args, by})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "calls.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// newID starts with the time, so a later object has a larger id: op orders images built in the same second by id,
// and a real build never finishes in the second the one before it did.
func newID() string {
	b := make([]byte, 24)
	rand.Read(b)
	return fmt.Sprintf("%016x", time.Now().UnixNano()) + hex.EncodeToString(b)
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

// fullRef adds docker's implied :latest to a reference without a tag.
func fullRef(ref string) string {
	if i := strings.LastIndex(ref, ":"); i < 0 || strings.Contains(ref[i:], "/") {
		return ref + ":latest"
	}
	return ref
}

func (s *state) image(ref string) *image {
	for _, im := range s.Images {
		for _, t := range im.RepoTags {
			if t == fullRef(ref) {
				return im
			}
		}
	}
	id := strings.TrimPrefix(ref, "sha256:")
	if len(id) >= 4 {
		for _, im := range s.Images {
			if strings.HasPrefix(strings.TrimPrefix(im.ID, "sha256:"), id) {
				return im
			}
		}
	}
	return nil
}

// tag moves ref to im: a tag names one image, so an older image keeps no claim on it.
func (s *state) tag(im *image, ref string) {
	ref = fullRef(ref)
	for _, o := range s.Images {
		o.RepoTags = remove(o.RepoTags, ref)
	}
	im.RepoTags = append(im.RepoTags, ref)
}

func (s *state) container(name string) *ctr {
	name = strings.TrimPrefix(name, "/")
	for _, c := range s.Containers {
		if c.Name == name {
			return c
		}
	}
	if len(name) >= 4 {
		for _, c := range s.Containers {
			if strings.HasPrefix(c.ID, name) {
				return c
			}
		}
	}
	return nil
}

func (s *state) volume(name string) *volume {
	for _, v := range s.Volumes {
		if v.Name == name {
			return v
		}
	}
	return nil
}

func (s *state) imageInUse(im *image) bool {
	return s.imageUser(im) != nil
}

func (s *state) volumeInUse(name string) bool {
	for _, c := range s.Containers {
		for _, m := range c.Mounts {
			if m.Type == "volume" && m.Name == name {
				return true
			}
		}
	}
	return false
}

func remove[T comparable](list []T, x T) []T {
	out := list[:0:0]
	for _, v := range list {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}

// imageUser is a container made from im, or nil.
func (s *state) imageUser(im *image) *ctr {
	for _, c := range s.Containers {
		if c.ImageID == im.ID {
			return c
		}
	}
	return nil
}

// named lists the images image ls REPO[:TAG] shows: all of them for no reference.
func (s *state) named(refs []string) []*image {
	if len(refs) == 0 {
		return s.Images
	}
	var out []*image
	for _, im := range s.Images {
		if slices.ContainsFunc(im.RepoTags, func(t string) bool {
			return slices.ContainsFunc(refs, func(r string) bool { return t == fullRef(r) || t[:strings.LastIndex(t, ":")] == r })
		}) {
			out = append(out, im)
		}
	}
	return out
}
