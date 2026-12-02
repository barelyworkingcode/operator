package projecthost

import (
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mount"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/template"
)

// Work is where the project folder sits in the container.
const Work = "/work"

// NodeCmd is the container's main process: its node, which ends with its session.
var NodeCmd = []string{"/usr/local/bin/op", "node", "up", "--foreground", "--end-with-session", "10s"}

// Spec is the host row and the create spec of a project's container. The container gets one mount,
// the resolved project folder at /work. The template's mounts are dropped, and the spec holds no
// environment variable but TZ (a zone name), no port and no label but the project name and node id, so a secret has no way in.
func Spec(p project.Project, dir string, t template.Template, image, rev, nodeID string) (hosts.Host, container.CreateSpec) {
	mode := p.EffectiveMode()
	m := mount.Mount{Source: dir, Target: Work, Mode: "rw"}
	host := hosts.Host{Name: p.Host, Kind: hosts.KindContainer, Container: &hosts.Container{
		Template: t.Name, TemplateRevision: rev, Image: image, Lifetime: mode,
		CPUs: t.CPUs, Memory: t.Memory, Mounts: []hosts.Mount{{Mount: m, Origin: hosts.OriginHost}},
		NodeMain: true, Project: p.Name,
	}}
	spec := container.CreateSpec{
		Name: p.Host, Image: image, CPUs: t.CPUs, Memory: t.Memory, Init: true,
		Mounts:     []container.Mount{{Source: dir, Target: Work}},
		Labels:     map[string]string{container.ProjectLabel: p.Name, container.NodeIDLabel: nodeID},
		AutoRemove: mode == project.ModeEphemeral,
		CapDropAll: true, NoNewPrivs: true, PidsLimit: 1024,
		Cmd: append([]string(nil), NodeCmd...), TZ: HostZone(),
	}
	host.Container.HostKey, spec.HostKeySum = hosts.NewHostKey()
	return host, spec
}
