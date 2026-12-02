// Package cloudhv runs each container as a Cloud Hypervisor micro VM on Linux: the template's image is a
// read-only ext4 root (build.go), each VM has its own writable ext4 disk and a seed disk made fresh for each
// boot, and op reaches the VM's node over vsock (vsock.go), never over exec or a host port. PID 1 in the
// guest is op vm-init (internal/vminit).
package cloudhv

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/state"
	"barelyworkingcode/operator/internal/vminit"
)

const (
	chBin = "cloud-hypervisor"
	// kernelPath and poolPath are where the host's setup puts the pinned guest kernel and the TAP pool.
	kernelPath = "/usr/local/share/cloud-hypervisor/vmlinux"
	poolPath   = "/etc/op-vm/pool.conf"
	// channelPort is the guest vsock port the node's channel listens on.
	channelPort = 7799
	// overlaySize is the apparent size of a VM's own disk; the file is sparse.
	overlaySize   = 20 << 30
	defaultCPUs   = 2
	defaultMemMiB = 2048
	// bootWait bounds the wait for the VMM's API socket to answer after launch.
	bootWait = 30 * time.Second
	// stopWait and killWait bound each step of Stop: the power button, the VMM's shutdown, SIGKILL.
	stopWait = 10 * time.Second
	killWait = 5 * time.Second
	pollStep = 100 * time.Millisecond
	// sunPathMax is the longest path a Unix socket address holds.
	sunPathMax = 107
)

// Error is a failure of the cloudhv engine; kind, when set, is the container error it matches.
type Error struct {
	Op   string
	Msg  string
	kind error
}

func (e *Error) Error() string        { return "cloudhv " + e.Op + ": " + e.Msg }
func (e *Error) Is(target error) bool { return e.kind != nil && target == e.kind }

func unavailable(op, format string, a ...any) error {
	return &Error{Op: op, Msg: fmt.Sprintf(format, a...), kind: container.ErrUnavailable}
}

func (e missingBin) Is(target error) bool {
	return target == container.ErrNotInstalled || target == container.ErrUnavailable
}

func notFound(op, name string) error {
	return &Error{Op: op, Msg: name + " does not exist", kind: container.ErrNotFound}
}

// Runtime is the cloudhv engine. Everything it holds is under dir: images/ (the ext4 roots and their
// metadata), instances/<name>/ (one VM each, 0700) and leases/ (which VM holds which TAP).
type Runtime struct {
	stateDir string
	dir      string
	kernel   string
	pool     string
	host     host
}

// host is what the engine asks of the machine: where a tool is, whether /dev/kvm opens, whether a file is there.
type host struct {
	lookPath func(string) (string, error)
	openKVM  func() error
	stat     func(string) error
	tapOwner func(tap string) (int, error) // the uid that owns a TAP device
	// requiredSlice is the slice the host's setup runs this account's VMs in (op-workers.slice when it installed
	// op-node.service for this account), or "" when the host declares none.
	requiredSlice func() string
	ownCgroup     func() string // this process's cgroup v2 path
}

func realHost() host {
	return host{
		lookPath: exec.LookPath,
		openKVM: func() error {
			f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
			if err == nil {
				f.Close()
			}
			return err
		},
		stat: func(p string) error { _, err := os.Stat(p); return err },
		tapOwner: func(tap string) (int, error) {
			b, err := os.ReadFile("/sys/class/net/" + tap + "/owner")
			if err != nil {
				return 0, err
			}
			return strconv.Atoi(strings.TrimSpace(string(b)))
		},
		requiredSlice: hostSlice,
		ownCgroup: func() string {
			b, _ := os.ReadFile("/proc/self/cgroup")
			return strings.TrimSpace(string(b))
		},
	}
}

// New is the engine of the state folder op uses by default.
func New() *Runtime {
	s, err := state.Dir()
	if err != nil {
		return &Runtime{kernel: kernelPath, pool: poolPath, host: realHost()}
	}
	return NewIn(s)
}

// NewIn is the engine of the state folder stateDir: a node passes its own.
func NewIn(stateDir string) *Runtime {
	return &Runtime{stateDir: stateDir, dir: filepath.Join(stateDir, "vm"), kernel: kernelPath, pool: poolPath, host: realHost()}
}

func (r *Runtime) Name() string { return container.CloudHV }

// Capabilities: a VM with its own kernel; no exec; op vm-init runs the node as dev with no_new_privs
// whatever the image's USER says; no host folder is mounted, so a worker's cache and history live on the VM's own disk.
func (r *Runtime) Capabilities() container.Capabilities {
	return container.Capabilities{
		Isolation: container.IsolationVM, Exec: false, UserFromImage: false,
		MemoryCap: true, PidsLimit: false, NoNewPrivs: true, BindOwnership: false, Storage: container.StorageNone,
	}
}

// Arch is op's own: the VM runs on the machine op runs on.
func (r *Runtime) Arch(context.Context) (string, error) { return runtime.GOARCH, nil }

func (r *Runtime) Advice(a container.Advice, arg string) string {
	switch a {
	case container.AdviceStart:
		return "check read and write access to /dev/kvm, a free TAP in " + r.pool + " and the kernel at " + r.kernel
	case container.AdviceInstall:
		return "install cloud-hypervisor, buildah and e2fsprogs, and the pinned guest kernel at " + r.kernel
	case container.AdviceRemoveContainer:
		return "op container rm " + arg + " --destroy --yes"
	case container.AdviceListImages:
		return "ls " + filepath.Join(r.dir, "images")
	}
	return ""
}

// instance is one VM's record, instance.json in its folder. It holds no secret: the host key is there as its hash.
type instance struct {
	Name       string            `json:"name"`
	Image      string            `json:"image"`
	CPUs       int               `json:"cpus"`
	MemoryMiB  int               `json:"memory_mib"`
	Labels     map[string]string `json:"labels,omitempty"`
	Network    bool              `json:"network"`
	TZ         string            `json:"tz,omitempty"`
	HostKeySum string            `json:"host_key_sum"`
	AutoRemove bool              `json:"auto_remove,omitempty"`
	Mounts     []string          `json:"mounts,omitempty"` // the guest folders of the snapshot disks, in disk order
	Created    time.Time         `json:"created"`
	Finished   time.Time         `json:"finished,omitzero"`
}

var vmName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,62}$`)

func (r *Runtime) instanceDir(name string) string { return filepath.Join(r.dir, "instances", name) }

func (r *Runtime) file(name, f string) string { return filepath.Join(r.instanceDir(name), f) }

func (r *Runtime) load(name string) (instance, error) {
	var inst instance
	if !vmName.MatchString(name) {
		return inst, notFound("inspect", name)
	}
	b, err := os.ReadFile(r.file(name, "instance.json"))
	if errors.Is(err, os.ErrNotExist) {
		return inst, notFound("inspect", name)
	}
	if err != nil {
		return inst, err
	}
	if err := json.Unmarshal(b, &inst); err != nil {
		return inst, fmt.Errorf("read the record of VM %s: %w", name, err)
	}
	return inst, nil
}

func (r *Runtime) save(inst instance) error {
	return atomicfile.WriteJSON(r.file(inst.Name, "instance.json"), inst, 0o600)
}

// Create makes the VM's folder, its own sparse disk and a read-only disk for each read-only host folder in
// spec (a snapshot taken now). It starts nothing.
func (r *Runtime) Create(ctx context.Context, spec container.CreateSpec) (err error) {
	if err := r.Check(ctx); err != nil {
		return err
	}
	if !vmName.MatchString(spec.Name) {
		return &Error{Op: "create", Msg: fmt.Sprintf("%q is not a VM name: a-z, 0-9, . and -", spec.Name)}
	}
	if _, err := r.readImage(spec.Image); errors.Is(err, container.ErrNotFound) {
		return container.ImageMissing(spec.Image)
	} else if err != nil {
		return err
	}
	if spec.Net == container.NetLoopbackPort {
		return &Error{Op: "create", Msg: "a VM publishes no port: its node is reached over vsock"}
	}
	if spec.HostKeySum == "" {
		return &Error{Op: "create", Msg: "a VM needs a host key: its node rates no caller operator without one"}
	}
	mem, err := memoryMiB(spec.Memory)
	if err != nil {
		return &Error{Op: "create", Msg: err.Error()}
	}
	dir := r.instanceDir(spec.Name)
	if p := filepath.Join(dir, "vsock.sock"); len(p) > sunPathMax {
		return &Error{Op: "create", Msg: fmt.Sprintf("the VM's socket path %s is over %d bytes: use a shorter state folder", p, sunPathMax)}
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); errors.Is(err, os.ErrExist) {
		return &Error{Op: "create", Msg: "VM " + spec.Name + " exists"}
	} else if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	cpus := spec.CPUs
	if cpus <= 0 {
		cpus = defaultCPUs
	}
	inst := instance{
		Name: spec.Name, Image: spec.Image, CPUs: cpus, MemoryMiB: mem, Labels: spec.Labels,
		Network: !noNet && spec.Net != container.NetNone, TZ: spec.TZ, HostKeySum: spec.HostKeySum,
		AutoRemove: spec.AutoRemove, Created: time.Now().UTC(),
	}
	for i, m := range spec.Mounts {
		if m.Volume || !m.ReadOnly {
			return &Error{Op: "create", Msg: fmt.Sprintf("a VM mounts no host folder or volume (%s on %s): only a read-only folder, as a snapshot disk", m.Source, m.Target)}
		}
		if err := r.snapshot(ctx, m.Source, filepath.Join(dir, fmt.Sprintf("mount-%d.ext4", i))); err != nil {
			return err
		}
		inst.Mounts = append(inst.Mounts, m.Target)
	}
	if err := r.newDisk(ctx, filepath.Join(dir, "overlay.ext4"), overlaySize, ""); err != nil {
		return err
	}
	return r.save(inst)
}

// launch boots the VM in this process: it leases a TAP, writes a fresh seed disk with a fresh channel token, and
// launches the VMM in its own session, so the VM outlives this process. It returns once the VMM's API answers.
// The VMM is this process's child and stays in its cgroup: Start runs it in the node (launch.go).
func (r *Runtime) launch(ctx context.Context, name string) (err error) {
	if err := r.inSlice(); err != nil {
		return err
	}
	inst, err := r.load(name)
	if err != nil {
		return err
	}
	if r.alive(name) {
		return nil
	}
	if err := r.Check(ctx); err != nil {
		return err
	}
	if err := os.Chmod(r.instanceDir(name), 0o700); err != nil {
		return err
	}
	meta, err := r.readImage(inst.Image)
	if err != nil {
		return err
	}
	var lease *slot
	if inst.Network {
		// No := here: the deferred release below reads Start's own err.
		var pool []slot
		if pool, err = r.usablePool(); err != nil {
			return err
		}
		var s slot
		if s, err = r.leases().acquire(name, pool, r.alive); err != nil {
			return err
		}
		lease = &s
		defer func() {
			if err != nil {
				_ = r.leases().release(name)
			}
		}()
	}
	token, err := newToken()
	if err != nil {
		return err
	}
	if err := atomicfile.Write(r.file(name, "token"), []byte(token+"\n"), 0o600); err != nil {
		return err
	}
	seed := vminit.Seed{HostKeySHA256: inst.HostKeySum, ChannelToken: token, ChannelPort: channelPort, TZ: inst.TZ, Env: meta.Env}
	for i, target := range inst.Mounts {
		seed.Mounts = append(seed.Mounts, vminit.SeedMount{Device: "/dev/vd" + string(rune('d'+i)), Target: target})
	}
	if err := r.writeSeedDisk(ctx, name, seed); err != nil {
		return err
	}
	for _, f := range []string{"api.sock", "vsock.sock"} {
		_ = os.Remove(r.file(name, f))
	}
	ch, err := r.host.lookPath(chBin)
	if err != nil {
		return notInstalled(chBin)
	}
	log, err := os.OpenFile(r.file(name, "vmm.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(ch, r.args(inst, r.imageFile(inst.Image), lease)...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = newSession()
	if err := cmd.Start(); err != nil {
		return unavailable("start", "cannot run %s: %v", chBin, err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}() // reap it if it ends while this process lives
	// From here a failure ends the VMM before the deferred release above frees its TAP: a VMM left running
	// would share the TAP with the next VM.
	defer func() {
		if err != nil {
			_ = cmd.Process.Kill()
			r.waitGone(context.Background(), name, killWait)
		}
	}()
	var pidStart string
	if pidStart, err = writePid(r.file(name, "vmm.pid"), cmd.Process.Pid); err != nil {
		return err
	}
	inst.Finished = time.Time{}
	if err := r.save(inst); err != nil {
		return err
	}
	if err := r.waitAPI(ctx, name); err != nil {
		return err
	}
	// The VMM makes its sockets with the umask: only op's account may reach them.
	for _, f := range []string{"api.sock", "vsock.sock"} {
		if err := os.Chmod(r.file(name, f), 0o600); err != nil {
			return err
		}
	}
	pid := cmd.Process.Pid
	go func() {
		<-exited
		if r.pidMatches(name, pid, pidStart) {
			_ = r.settle(name, true)
		}
	}()
	return nil
}

// waitAPI waits for the VMM's API socket to answer, and fails at once when the VMM has ended.
func (r *Runtime) waitAPI(ctx context.Context, name string) error {
	deadline := time.Now().Add(bootWait)
	api := apiClient{sock: r.file(name, "api.sock")}
	for {
		if err := api.ping(ctx); err == nil {
			return nil
		}
		if !r.alive(name) {
			return &Error{Op: "start", Msg: fmt.Sprintf("the VMM of %s ended at start: %s", name, lastLine(r.file(name, "vmm.log")))}
		}
		if time.Now().After(deadline) {
			return &Error{Op: "start", Msg: fmt.Sprintf("the VMM of %s did not answer on its API socket within %s", name, bootWait)}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollStep):
		}
	}
}

func (r *Runtime) nested() bool {
	if r.stateDir == "" {
		return false
	}
	f, err := hosts.Load(r.stateDir)
	if err != nil {
		return false
	}
	local, ok := f.Find(hosts.Local)
	return ok && local.Isolation != nil && local.Isolation.Nested
}

// args is the VMM's command line. It holds paths and the network slot, never the token or the host key.
func (r *Runtime) args(inst instance, image string, lease *slot) []string {
	cmdline := "console=ttyS0 root=/dev/vda ro rootfstype=ext4 panic=1"
	if lease != nil {
		cmdline += fmt.Sprintf(" ip=%s::%s:%s::eth0:off:%s:%s", lease.IP, lease.GW, lease.Mask, lease.DNS1, lease.DNS2)
	}
	cmdline += " init=/usr/local/bin/op -- vm-init"
	disks := []string{
		"path=" + image + ",readonly=on,image_type=raw",
		"path=" + r.file(inst.Name, "overlay.ext4") + ",image_type=raw",
		"path=" + r.file(inst.Name, "seed.img") + ",readonly=on,image_type=raw",
	}
	for i := range inst.Mounts {
		disks = append(disks, "path="+r.file(inst.Name, fmt.Sprintf("mount-%d.ext4", i))+",readonly=on,image_type=raw")
	}
	cpus := "boot=" + strconv.Itoa(inst.CPUs)
	if r.nested() {
		cpus += ",nested=on"
	}
	a := []string{
		"--kernel", r.kernel, "--cmdline", cmdline,
		"--cpus", cpus, "--memory", "size=" + strconv.Itoa(inst.MemoryMiB) + "M",
		"--disk",
	}
	a = append(a, disks...)
	if lease != nil {
		a = append(a, "--net", "tap="+lease.Tap+",mac="+lease.MAC)
	}
	return append(a,
		"--vsock", "cid=3,socket="+r.file(inst.Name, "vsock.sock"),
		"--api-socket", "path="+r.file(inst.Name, "api.sock"),
		"--serial", "file="+r.file(inst.Name, "serial.log"), "--console", "off",
		"--seccomp", "true",
	)
}

// Stop presses the VM's power button, then asks the VMM to shut down, then kills it, waiting a bounded
// time after each. The node normally ends first (node.down), and op vm-init powers the VM off.
func (r *Runtime) Stop(ctx context.Context, name string) error {
	if _, err := r.load(name); err != nil {
		return err
	}
	if pid, ok := r.vmmPid(name); ok {
		api := apiClient{sock: r.file(name, "api.sock")}
		_ = api.put(ctx, "vm.power-button")
		if !r.waitGone(ctx, name, stopWait) {
			_ = api.put(ctx, "vmm.shutdown")
			if !r.waitGone(ctx, name, killWait) {
				_ = kill(pid)
				r.waitGone(ctx, name, killWait)
			}
		}
	}
	return r.settle(name, true)
}

func (r *Runtime) waitGone(ctx context.Context, name string, bound time.Duration) bool {
	deadline := time.Now().Add(bound)
	for r.alive(name) {
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		time.Sleep(pollStep)
	}
	return true
}

// settle records a VM that is not running: its TAP goes back to the pool and the time it ended is kept.
// Stop and Destroy free the TAP at once; a reader (force false) frees only a lease past a start's window.
func (r *Runtime) settle(name string, force bool) error {
	if r.alive(name) {
		return nil
	}
	free := r.leases().releaseStale
	if force {
		free = r.leases().release
	}
	if err := free(name); err != nil {
		return err
	}
	inst, err := r.load(name)
	if err != nil || !inst.Finished.IsZero() {
		return err
	}
	inst.Finished = time.Now().UTC()
	return r.save(inst)
}

// Destroy kills the VMM if it runs, gives its TAP back and removes the VM's folder: its disks, sockets and logs.
func (r *Runtime) Destroy(ctx context.Context, name string) error {
	if !vmName.MatchString(name) {
		return notFound("destroy", name)
	}
	dir := r.instanceDir(name)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		_ = r.leases().release(name)
		return notFound("destroy", name)
	} else if err != nil {
		return err
	}
	if pid, ok := r.vmmPid(name); ok {
		_ = kill(pid)
		r.waitGone(ctx, name, killWait)
	}
	if err := r.leases().release(name); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// Inspect reads the VM's record and whether its VMM runs. A VM whose VMM has ended, after a host reboot
// too, is settled as stopped, and an auto-remove one is destroyed.
func (r *Runtime) Inspect(ctx context.Context, name string) (container.Container, error) {
	inst, err := r.load(name)
	if err != nil {
		return container.Container{}, err
	}
	st := "running"
	if !r.alive(name) {
		if inst.AutoRemove {
			if err := r.Destroy(ctx, name); err != nil {
				return container.Container{}, err
			}
			return container.Container{}, notFound("inspect", name)
		}
		if err := r.settle(name, false); err != nil {
			return container.Container{}, err
		}
		st = "stopped"
	}
	return container.Container{Name: name, Image: inst.Image, State: st, CPUs: inst.CPUs,
		MemoryLimitBytes: int64(inst.MemoryMiB) << 20, Labels: inst.Labels}, nil
}

func (r *Runtime) List(ctx context.Context, names []string) ([]container.Container, error) {
	var out []container.Container
	for _, n := range names {
		c, err := r.Inspect(ctx, n)
		if errors.Is(err, container.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// Usage is the resident memory of each running VM's VMM; CPU time is not read.
func (r *Runtime) Usage(_ context.Context, names []string) ([]container.Usage, error) {
	var out []container.Usage
	for _, n := range names {
		inst, err := r.load(n)
		if err != nil {
			continue
		}
		pid, ok := r.vmmPid(n)
		if !ok {
			continue
		}
		out = append(out, container.Usage{Name: n, MemoryUsedBytes: residentBytes(pid), MemoryLimitBytes: int64(inst.MemoryMiB) << 20})
	}
	return out, nil
}

func (r *Runtime) Exec(context.Context, string, container.ExecSpec) (int, error) {
	return 0, &Error{Op: "exec", Msg: "a VM has no exec: its node is reached over the channel"}
}

// A VM keeps its storage on its own disk: the engine holds no volumes.
func (r *Runtime) Volume(context.Context, string) (container.VolumeState, error) {
	return container.VolumeAbsent, nil
}

func (r *Runtime) CreateVolume(context.Context, string, map[string]string) error {
	return &Error{Op: "volume", Msg: "the cloudhv engine holds no volumes"}
}

func (r *Runtime) RemoveVolume(_ context.Context, name string) error { return notFound("volume", name) }

func newToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// memoryMiB reads a size such as 2g, 512m or 4096 (MiB); "" is the default.
func memoryMiB(s string) (int, error) {
	if s == "" {
		return defaultMemMiB, nil
	}
	low := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), "b")
	mult := 1
	switch {
	case strings.HasSuffix(low, "g"):
		mult, low = 1024, strings.TrimSuffix(low, "g")
	case strings.HasSuffix(low, "m"):
		low = strings.TrimSuffix(low, "m")
	}
	n, err := strconv.Atoi(low)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("memory %q is not a size such as 2g or 512m", s)
	}
	if n*mult < 256 {
		return 0, fmt.Errorf("memory %q is under the 256m a VM needs", s)
	}
	return n * mult, nil
}

// lastLine is the last line of a log, for an error that names why the VMM ended.
func lastLine(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "no log"
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
