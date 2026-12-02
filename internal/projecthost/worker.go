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
	"barelyworkingcode/operator/internal/template"
	"barelyworkingcode/operator/internal/workers"
)

// MirrorMount is where the read-only bare mirror sits in a worker's container.
const MirrorMount = "/mirror"

const workerTemplate = "worker"

// Worker defaults, for a template that sets neither.
const (
	workerCPUs   = 4
	workerMemory = "2g"
)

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

func WorkerTemplate(projects []project.Project, resolvedDir string, set workers.Setting) string {
	return WorkerTemplateFor(projects, "", resolvedDir, set)
}

// WorkerTemplateFor picks the worker template: the explicit project's worker_template first,
// then the folder match's, then the node's workers.json template, then the built-in worker template.
func WorkerTemplateFor(projects []project.Project, name, resolvedDir string, set workers.Setting) string {
	file := project.File{Projects: projects}
	if name != "" {
		if p, ok := file.Find(name); ok && p.WorkerTemplate != "" {
			return p.WorkerTemplate
		}
	}
	if resolvedDir != "" {
		home, _ := os.UserHomeDir()
		if p, ok := file.ForDir(home, resolvedDir); ok && p.WorkerTemplate != "" {
			return p.WorkerTemplate
		}
	}
	if set.Template != "" {
		return set.Template
	}
	return workerTemplate
}

// WorkerOptions are the inputs of WorkerSpec.
type WorkerOptions struct {
	Dir                 string
	Key, Host           string // project key, worker host name
	Template            template.Template
	Image, Rev, Runtime string // runtime: the engine name the row records
	Mirror              string // host path of the bare mirror
	Cache               string // a volume name, a host folder, or "" for none
	Home                string // the image user's home in the container, e.g. /home/dev
	CodexAuthDir        string // "" mounts nothing
	Topic, Node         string // topic the container serves and the node that made it; "" sets no label
	NodeID              string // the id of the node that made it; labels the container
}

// WorkerSpec is the host row and create spec of one worker's container. It holds no environment
// variable but TZ, no port and no label but the project key, topic, node and node id, so a secret has no way in.
func WorkerSpec(o WorkerOptions) (hosts.Host, container.CreateSpec) {
	cpus, mem := o.Template.CPUs, o.Template.Memory
	if cpus == 0 {
		cpus = workerCPUs
	}
	if mem == "" {
		mem = workerMemory
	}
	cacheTarget := o.Home + "/.cache"
	var mounts []container.Mount
	var rowMounts []hosts.Mount
	if o.Mirror != "" {
		mounts = append(mounts, container.Mount{Source: o.Mirror, Target: MirrorMount, ReadOnly: true})
		rowMounts = append(rowMounts, hosts.Mount{Mount: mount.Mount{Source: o.Mirror, Target: MirrorMount, Mode: "ro"}, Origin: hosts.OriginHost})
	}
	if o.Cache != "" {
		mounts = append(mounts, storageMount(o.Cache, cacheTarget))
		if filepath.IsAbs(o.Cache) { // a volume name is not a host path, so the row does not record it
			rowMounts = append(rowMounts, hosts.Mount{Mount: mount.Mount{Source: o.Cache, Target: cacheTarget, Mode: "rw"}, Origin: hosts.OriginHost})
		}
	}
	host := hosts.Host{Name: o.Host, Kind: hosts.KindContainer, Container: &hosts.Container{
		Template: o.Template.Name, TemplateRevision: o.Rev, Image: o.Image, Lifetime: hosts.Persistent,
		CPUs: cpus, Memory: mem, Mounts: rowMounts, NodeMain: true, Runtime: o.Runtime, Project: o.Key, Worker: true,
		Dir: o.Dir, Topic: o.Topic,
	}}
	labels := map[string]string{container.ProjectLabel: o.Key, container.NodeIDLabel: o.NodeID}
	if o.Topic != "" {
		labels[container.TopicLabel] = o.Topic
	}
	if o.Node != "" {
		labels[container.NodeLabel] = o.Node
	}
	spec := container.CreateSpec{
		Name: o.Host, Image: o.Image, CPUs: cpus, Memory: mem, Init: true, Mounts: mounts,
		Labels:     labels,
		CapDropAll: true, NoNewPrivs: true, PidsLimit: 1024,
		Cmd: append([]string(nil), NodeCmd...), TZ: HostZone(),
	}
	host.Container.HostKey, spec.HostKeySum = hosts.NewHostKey()
	return host, spec
}

// storageMount mounts a worker's cache: a host folder when source is a path, else the engine's volume of that name.
func storageMount(source, target string) container.Mount {
	return container.Mount{Source: source, Target: target, Volume: !filepath.IsAbs(source)}
}
