// Package krun drives Podman with the libkrun runtime: each container is its own micro VM with its
// own kernel. libkrun cannot exec into a running VM, so Open is the channel (channel.go), not exec.
// Both adapters share argument code in internal/container/engine.
package krun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/container/engine"
)

const (
	bin = "podman"
	// runtimeName is what podman's --runtime resolves to the libkrun build of crun.
	runtimeName = "krun"
	// guestPort is where the node's channel listens in the guest. Podman publishes it on a free
	// port of the host's loopback.
	guestPort = 7799
	// uid and gid of the image's dev user. keep-id maps the account that runs podman to them, so a
	// bind mount has the owner the guest user expects.
	devID = 1000
	// tokenSecretPrefix names the podman secret that carries a container's first channel token.
	tokenSecretPrefix = "op-channel-first-"
	// nextSecretPrefix names the secret that holds the token the next channel presents. The two prefixes
	// differ before the container name, so no host name can make one VM's secret another's.
	nextSecretPrefix = "op-channel-next-"
	tokenFile        = "/run/op-channel-token"

	// The names the node reads (internal/node/channel.go). The node's package is not imported: it pulls in the whole node.
	channelPortEnv      = "OP_CHANNEL_PORT"
	channelTokenFileEnv = "OP_CHANNEL_TOKEN_FILE"
)

// Runtime is the krun engine. A channel token is honoured once and each channel hands back the next,
// so the token the next channel must present lives in a podman secret (curName) that
// any op of the same account can read: `op launch` creates the VM, and `op wait` or `op container shell`
// are other processes.
type Runtime struct {
	*engine.Inventory
}

func New() *Runtime {
	return &Runtime{Inventory: &engine.Inventory{Engine: &engine.Engine{Bin: bin, Prog: bin, Classify: classify}}}
}

func (r *Runtime) Name() string { return container.Krun }

// Capabilities: a VM with its own kernel; no exec; the image's USER is not relied on (the entry drops
// root itself); a bind keeps the host owner as dev through keep-id.
func (r *Runtime) Capabilities() container.Capabilities {
	return container.Capabilities{
		Isolation: container.IsolationVM, Exec: false, UserFromImage: false,
		MemoryCap: true, PidsLimit: true, NoNewPrivs: true, BindOwnership: true, Storage: container.StorageFolder,
	}
}

func classify(_, stderr string) error {
	low := strings.ToLower(stderr)
	switch {
	case strings.Contains(low, "no such"), strings.Contains(low, "no container with name or id"),
		strings.Contains(low, "image not known"), strings.Contains(low, "no volume with name"):
		return container.ErrNotFound
	}
	return nil
}

func (r *Runtime) Usage(ctx context.Context, names []string) ([]container.Usage, error) {
	if len(names) == 0 {
		return nil, nil
	}
	out, err := r.Run(ctx, "stats", append([]string{"stats", "--no-stream", "--format", "{{.Name}}|{{.MemUsage}}", "--"}, names...)...)
	if err != nil {
		return nil, err
	}
	want := engine.Set(names)
	var list []container.Usage
	for _, line := range strings.Split(string(out), "\n") {
		name, mem, ok := strings.Cut(strings.TrimSpace(line), "|")
		if !ok || !want[name] {
			continue
		}
		used, limit, err := engine.ParseMemUsage(mem)
		if err != nil {
			continue
		}
		list = append(list, container.Usage{Name: name, MemoryUsedBytes: used, MemoryLimitBytes: limit})
	}
	return list, nil
}

// vmArgs are what a rootless libkrun VM needs: the kvm group kept across the user namespace, or the
// VM cannot open /dev/kvm; and the account mapped to dev, so binds are writable by it.
func vmArgs(euid int) []string {
	args := []string{"--group-add", "keep-groups"}
	if euid != 0 {
		args = append(args, "--userns", fmt.Sprintf("keep-id:uid=%d,gid=%d", devID, devID))
	}
	return args
}

// secretName is the secret mounted into the VM: the first token, never changed.
func secretName(container string) string { return tokenSecretPrefix + container }

// curName is the secret that holds the token the next channel presents.
func curName(container string) string { return nextSecretPrefix + container }

// putToken stores the token on stdin, so it is on no command line.
func (r *Runtime) putToken(ctx context.Context, secret, token string) error {
	_, err := r.RunIn(ctx, []byte(token), "secret create", "secret", "create",
		"--label", container.VolumeLabelKey+"="+container.VolumeLabelValue, "--replace", secret, "-")
	return err
}

func (r *Runtime) readToken(ctx context.Context, name string) (string, error) {
	out, err := r.Run(ctx, "secret inspect", "secret", "inspect", "--showsecret", "--format", "{{.SecretData}}", "--", curName(name))
	if errors.Is(err, container.ErrNotFound) {
		return "", r.Err("open", "no channel token for "+name+": it was not made by op, or its VM is gone", nil)
	}
	return strings.TrimSpace(string(out)), err
}

func (r *Runtime) Create(ctx context.Context, spec container.CreateSpec) error {
	if spec.Net == container.NetNone {
		return r.Err("create", "a krun VM has no way in without a network: net none is not available", nil)
	}
	secret := secretName(spec.Name)
	args, err := r.CreateArgs(spec, engine.CreateOptions{
		Prefix:    []string{"--runtime", runtimeName},
		PullNever: true,
		Extra:     vmArgs(os.Geteuid()),
		PublishFlag: "-p",
		PostHardening: []string{
			"-p", fmt.Sprintf("127.0.0.1::%d", guestPort),
			"--secret", fmt.Sprintf("%s,type=mount,target=%s,uid=%d,mode=0400", secret, tokenFile, devID),
			"--env", fmt.Sprintf("%s=%d", channelPortEnv, guestPort),
			"--env", channelTokenFileEnv + "=" + tokenFile,
		},
	})
	if err != nil {
		return err
	}
	if ok, err := r.ImageExists(ctx, spec.Image); err != nil {
		return err
	} else if !ok {
		return container.ImageMissing(spec.Image)
	}
	token, err := container.NewToken()
	if err != nil {
		return r.Err("create", "cannot make a channel token: "+err.Error(), nil)
	}
	// The token reaches podman on stdin: not on a command line, not in the environment.
	if err := r.putToken(ctx, secret, token); err != nil {
		return err
	}
	if err := r.putToken(ctx, curName(spec.Name), token); err != nil {
		_ = r.removeSecrets(ctx, spec.Name)
		return err
	}
	if _, err := r.Run(ctx, "create", args...); err != nil {
		_ = r.removeSecrets(ctx, spec.Name)
		return err
	}
	return nil
}

// Start returns once podman reports the VM running. Whether the node answers is the channel's to say.
func (r *Runtime) Start(ctx context.Context, name string) error {
	// The node reads the first token from the mounted secret at every boot, so the token the host presents
	// goes back to that one: after a stop and a start the two would differ.
	first, err := r.Run(ctx, "secret inspect", "secret", "inspect", "--showsecret", "--format", "{{.SecretData}}", "--", secretName(name))
	if err == nil {
		if err := r.putToken(ctx, curName(name), strings.TrimSpace(string(first))); err != nil {
			return err
		}
	} else if !errors.Is(err, container.ErrNotFound) {
		return err
	}
	if _, err := r.Run(ctx, "start", "start", "--", name); err != nil {
		return err
	}
	raw, err := r.InspectRaw(ctx, "inspect", []string{name})
	if errors.Is(err, container.ErrNotFound) {
		// An ephemeral VM that died is already removed. podman logs is empty for a VM, so say where to look.
		return r.Err("start", "the VM "+name+" exited as soon as it started; podman keeps no log of it. Run `podman --runtime krun run --rm <image>` by hand to see why (a missing libkrunfw on the library path is one cause)", nil)
	}
	if err != nil {
		return err
	}
	if len(raw) == 0 || !raw[0].State.Running {
		return r.Err("start", "the VM "+name+" is not running after start", nil)
	}
	return nil
}

func (r *Runtime) Destroy(ctx context.Context, name string) error {
	_, err := r.Run(ctx, "rm", "rm", "--force", "-v", "--", name)
	if err != nil && !errors.Is(err, container.ErrNotFound) {
		return err
	}
	if serr := r.removeSecrets(ctx, name); serr != nil {
		return serr
	}
	return err
}

// removeSecrets removes both token secrets of a VM; one already gone is not an error.
func (r *Runtime) removeSecrets(ctx context.Context, name string) error {
	for _, s := range []string{secretName(name), curName(name)} {
		if _, err := r.Run(ctx, "secret rm", "secret", "rm", "--", s); err != nil && !errors.Is(err, container.ErrNotFound) {
			return err
		}
	}
	return nil
}

// Exec is not available: the handler of libkrun does not support it. Capabilities says so.
func (r *Runtime) Exec(context.Context, string, container.ExecSpec) (int, error) {
	return 0, r.Err("exec", "a krun VM cannot run a command in a running VM; use Open", nil)
}
