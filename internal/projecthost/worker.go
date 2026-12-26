package projecthost

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mount"
	"barelyworkingcode/operator/internal/project"
)

// MirrorMount is where the read-only bare mirror sits in a worker's container.
const MirrorMount = "/mirror"

var keyChars = regexp.MustCompile(`[^a-z0-9-]+`)

// WorkerKey is the project key of a resolved folder: the registered project's name, or base-hash.
func WorkerKey(projects []project.Project, resolvedDir string) string {
	home, _ := os.UserHomeDir()
	if p, ok := (project.File{Projects: projects}).ForDir(home, resolvedDir); ok {
		return p.Name
	}
	base := keyChars.ReplaceAllString(strings.ToLower(filepath.Base(resolvedDir)), "")
	if len(base) > 20 {
		base = base[:20]
	}
	sum := sha256.Sum256([]byte(resolvedDir))
	return strings.Trim(base+"-"+hex.EncodeToString(sum[:])[:6], "-")
}

// WorkerOptions are the inputs of WorkerSpec.
type WorkerOptions struct {
	Dir            string
	Key, Host      string // project key, worker host name
	CPUs           int    // 0 = project.DefaultEnvCPUs
	Memory         string // "" = project.DefaultEnvMemory
	Image, Runtime string // runtime: the engine name the row records
	Mirror         string // host path of the bare mirror
	Mount          string // host folder bound read-write at Work; "" = the worker clones the mirror
	Cache          string // a volume name, a host folder, or "" for none
	Home           string // the image user's home in the container, e.g. /home/dev
	Topic, Node    string // topic the container serves and the node that made it; "" sets no label
	NodeID         string // the id of the node that made it; labels the container
}

// WorkerSpec is the host row and create spec of one worker's container. It holds no environment
// variable but TZ, no port and no label but the project key, topic, node and node id, so a secret has no way in.
func WorkerSpec(o WorkerOptions) (hosts.Host, container.CreateSpec) {
	cpus, mem := o.CPUs, o.Memory
	if cpus == 0 {
		cpus = project.DefaultEnvCPUs
	}
	if mem == "" {
		mem = project.DefaultEnvMemory
	}
	cacheTarget := o.Home + "/.cache"
	var mounts []container.Mount
	var rowMounts []hosts.Mount
	if o.Mirror != "" {
		mounts = append(mounts, container.Mount{Source: o.Mirror, Target: MirrorMount, ReadOnly: true})
		rowMounts = append(rowMounts, hosts.Mount{Mount: mount.Mount{Source: o.Mirror, Target: MirrorMount, Mode: "ro"}, Origin: hosts.OriginHost})
	}
	if o.Mount != "" {
		mounts = append(mounts, container.Mount{Source: o.Mount, Target: Work})
		rowMounts = append(rowMounts, hosts.Mount{Mount: mount.Mount{Source: o.Mount, Target: Work, Mode: "rw"}, Origin: hosts.OriginHost})
	}
	if o.Cache != "" {
		mounts = append(mounts, storageMount(o.Cache, cacheTarget))
		if filepath.IsAbs(o.Cache) { // a volume name is not a host path, so the row does not record it
			rowMounts = append(rowMounts, hosts.Mount{Mount: mount.Mount{Source: o.Cache, Target: cacheTarget, Mode: "rw"}, Origin: hosts.OriginHost})
		}
	}
	labels := map[string]string{container.ProjectLabel: o.Key, container.NodeIDLabel: o.NodeID}
	if o.Topic != "" {
		labels[container.TopicLabel] = o.Topic
	}
	if o.Node != "" {
		labels[container.NodeLabel] = o.Node
	}
	return hardenedSpec(
		o.Host,
		&hosts.Container{
			Image: o.Image, Lifetime: hosts.Persistent,
			CPUs: cpus, Memory: mem, Mounts: rowMounts, Runtime: o.Runtime, Project: o.Key, Worker: true,
			Dir: o.Dir, Topic: o.Topic,
		},
		mounts,
		labels,
		false,
	)
}

// WorkMount is the host folder bound at Work in h's container, or "".
func WorkMount(h hosts.Host) string {
	for _, m := range h.Container.Mounts {
		if m.Target == Work {
			return m.Source
		}
	}
	return ""
}

// MountedBy finds a worker other than skip whose container can write dir. Host git must not run there: it obeys
// the .git/config the container can write.
func MountedBy(file hosts.File, dir, skip string) (hosts.Host, bool) {
	for _, h := range file.Hosts {
		if dir == "" || h.Name == skip || h.Container == nil || !h.Container.Worker {
			continue
		}
		if m := WorkMount(h); m != "" && within(dir, m) {
			return h, true
		}
	}
	return hosts.Host{}, false
}

// storageMount mounts a worker's cache: a host folder when source is a path, else the engine's volume of that name.
func storageMount(source, target string) container.Mount {
	return container.Mount{Source: source, Target: target, Volume: !filepath.IsAbs(source)}
}
