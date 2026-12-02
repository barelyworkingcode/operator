package vminit

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	devUID      = 1000
	devGID      = 1000
	devHome     = "/home/dev"
	workDir     = "/work"
	nodeBin     = "/usr/local/bin/op"
	dockerdBin  = "/usr/sbin/dockerd"
	dockerdLog  = "/run/dockerd.log"
	defaultPath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	disk        = "/dev/vdb" // the VM's own writable disk: the overlay's upper and work folders
	seedDisk    = "/dev/vdc" // read-only, made fresh by the host for each boot
	stage       = "/mnt"     // a tmpfs on the read-only base while the root is switched; the base's old root lands here
	// tokenFile holds the channel token for the node: dev's, 0400, on a tmpfs that dies with the VM.
	tokenFile = "/run/op/channel-token"
	// stopWait bounds the node's own shutdown after a SIGTERM, and then that of what is left.
	stopWait        = 15 * time.Second
	prSetNoNewPrivs = 38 // linux/prctl.h; the syscall package does not name it
)

var nodeArgs = []string{"node", "up", "--foreground", "--end-with-session", "10s"}

// Main is op vm-init: PID 1 of a worker VM. It prepares the guest, runs the node as dev, reaps every
// orphan, and powers the VM off when the node ends, on SIGTERM, or on any failure. It returns only when
// it is not PID 1.
func Main() int {
	if os.Getpid() != 1 {
		fmt.Fprintln(os.Stderr, "vm-init runs only as PID 1 of a worker VM")
		return 2
	}
	seed, err := boot()
	if err == nil {
		err = supervise(seed)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "vm-init: %v; powering off\n", err)
	}
	powerOff()
	return 1
}

// boot mounts the guest's filesystems, switches to the overlay root and makes what the node needs.
func boot() (Seed, error) {
	if err := mount("devtmpfs", "/dev", "devtmpfs", syscall.MS_NOSUID, "mode=0755"); err != nil && !errors.Is(err, syscall.EBUSY) {
		return Seed{}, err
	}
	reopenConsole()
	for _, m := range []struct{ src, dst, fs string }{{"proc", "/proc", "proc"}, {"sysfs", "/sys", "sysfs"}, {"tmpfs", stage, "tmpfs"}} {
		if err := mount(m.src, m.dst, m.fs, syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, ""); err != nil {
			return Seed{}, err
		}
	}
	seed, err := switchRoot()
	if err != nil {
		return Seed{}, err
	}
	if err := mountRuntime(); err != nil {
		return Seed{}, err
	}
	for _, m := range seed.Mounts {
		if err := os.MkdirAll(m.Target, 0o755); err != nil {
			return Seed{}, err
		}
		if err := mount(m.Device, m.Target, "ext4", syscall.MS_RDONLY|syscall.MS_NOSUID|syscall.MS_NODEV, ""); err != nil {
			return Seed{}, err
		}
	}
	if err := loopbackUp(); err != nil {
		return Seed{}, fmt.Errorf("bring up lo: %w", err)
	}
	pnp, _ := os.ReadFile("/proc/net/pnp")
	_ = os.Remove("/etc/resolv.conf") // may be a dangling link in the image
	if err := os.WriteFile("/etc/resolv.conf", resolvConf(pnp), 0o644); err != nil {
		return Seed{}, err
	}
	for _, dir := range []string{workDir, filepath.Join(devHome, ".op"), filepath.Dir(tokenFile)} {
		if err := ownedDir(dir); err != nil {
			return Seed{}, err
		}
	}
	if err := writeOwned(tokenFile, seed.ChannelToken); err != nil {
		return Seed{}, err
	}
	if err := os.Chmod("/dev/kvm", 0o666); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Seed{}, err
	}
	if err := startDockerd(); err != nil {
		return Seed{}, err
	}
	// Ctrl-Alt-Del becomes a SIGINT to this process instead of an instant reboot.
	_ = syscall.Reboot(syscall.LINUX_REBOOT_CMD_CAD_OFF)
	// No process the node starts gains privileges through setuid or file capabilities, as in a Docker worker.
	// On every thread: the fork that starts the node may run on any of them. It needs a build without cgo.
	if _, _, e := syscall.AllThreadsSyscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0); e != 0 {
		return Seed{}, fmt.Errorf("set no_new_privs: %w", e)
	}
	return seed, nil
}

// switchRoot mounts the VM's disk and makes the overlay of the read-only base
// (lower) and the disk (upper) the root. The base and the disk are then out of sight of the guest.
func switchRoot() (Seed, error) {
	seed, err := readSeedDisk()
	if err != nil {
		return Seed{}, err
	}
	diskDir, root := filepath.Join(stage, "disk"), filepath.Join(stage, "root")
	for _, d := range []string{diskDir, root} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return Seed{}, err
		}
	}
	if err := mount(disk, diskDir, "ext4", syscall.MS_NOSUID|syscall.MS_NODEV, ""); err != nil {
		return Seed{}, err
	}
	upper, work := filepath.Join(diskDir, "upper"), filepath.Join(diskDir, "work")
	for _, d := range []string{upper, work} {
		if err := os.Mkdir(d, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return Seed{}, err
		}
	}
	if err := mount("overlay", root, "overlay", 0, "lowerdir=/,upperdir="+upper+",workdir="+work); err != nil {
		return Seed{}, err
	}
	if _, err := os.Stat(filepath.Join(root, dockerdBin)); err == nil {
		// Bind an ext4 folder onto /var/lib/docker so Docker's overlay2 does not stack on overlayfs.
		dockerData := filepath.Join(diskDir, "docker")
		if err := os.Mkdir(dockerData, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return Seed{}, err
		}
		dockerMount := filepath.Join(root, "var/lib/docker")
		if err := os.MkdirAll(dockerMount, 0o700); err != nil {
			return Seed{}, err
		}
		if err := mount(dockerData, dockerMount, "", syscall.MS_BIND, ""); err != nil {
			return Seed{}, err
		}
	}
	for _, d := range []string{"/dev", "/proc", "/sys"} {
		if err := os.MkdirAll(root+d, 0o755); err != nil {
			return Seed{}, err
		}
		if err := mount(d, root+d, "", syscall.MS_MOVE, ""); err != nil {
			return Seed{}, err
		}
	}
	if err := os.MkdirAll(root+stage, 0o755); err != nil {
		return Seed{}, err
	}
	if err := syscall.Chdir(root); err != nil {
		return Seed{}, err
	}
	if err := syscall.PivotRoot(".", "."+stage); err != nil {
		return Seed{}, fmt.Errorf("pivot_root: %w", err)
	}
	if err := syscall.Chroot("."); err != nil {
		return Seed{}, err
	}
	if err := syscall.Chdir("/"); err != nil {
		return Seed{}, err
	}
	// The old root, its stage tmpfs and the raw disk go; the overlay keeps its own hold on the disk.
	if err := syscall.Unmount(stage, syscall.MNT_DETACH); err != nil {
		return Seed{}, fmt.Errorf("detach the base root: %w", err)
	}
	return seed, nil
}

func mountRuntime() error {
	_ = os.MkdirAll("/dev/pts", 0o755)
	_ = os.MkdirAll("/dev/shm", 0o755)
	const nosuid, nodev = syscall.MS_NOSUID, syscall.MS_NODEV
	for _, m := range []struct {
		src, dst, fs string
		flags        uintptr
		data         string
	}{
		{"tmpfs", "/run", "tmpfs", nosuid | nodev, "mode=0755"},
		{"tmpfs", "/tmp", "tmpfs", nosuid | nodev, "mode=1777"},
		{"tmpfs", "/dev/shm", "tmpfs", nosuid | nodev, "mode=1777"},
		// Not nodev: the ptys are device files, and a nodev mount refuses to open any. gid 5 is tty.
		{"devpts", "/dev/pts", "devpts", nosuid | syscall.MS_NOEXEC, "gid=5,mode=0620,ptmxmode=0666"},
	} {
		if err := mount(m.src, m.dst, m.fs, m.flags, m.data); err != nil {
			return err
		}
	}
	// /dev/ptmx opens this devpts's own ptmx, as on a host with a devpts per mount.
	if err := os.Remove("/dev/ptmx"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Symlink("pts/ptmx", "/dev/ptmx"); err != nil {
		return err
	}
	if _, err := os.Stat(dockerdBin); err == nil {
		if err := os.MkdirAll("/sys/fs/cgroup", 0o755); err == nil {
			if err := mount("cgroup2", "/sys/fs/cgroup", "cgroup2", nosuid|nodev|syscall.MS_NOEXEC, ""); err != nil &&
				!errors.Is(err, syscall.ENODEV) && !errors.Is(err, syscall.EBUSY) {
				return err
			}
		}
	}
	return nil
}

func startDockerd() error {
	if _, err := os.Stat(dockerdBin); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	logFile, err := os.OpenFile(dockerdLog, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("open %s: %w", dockerdLog, err)
	}
	defer logFile.Close()
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer devNull.Close()
	// The guest kernel has no nf_tables or loadable modules, so disable iptables and the bridge;
	// containers run with --network none while the daemon pulls images on the VM's network.
	proc, err := os.StartProcess(dockerdBin, []string{dockerdBin, "-G", "dev", "--iptables=false", "--bridge=none"}, &os.ProcAttr{
		Dir:   "/",
		Env:   []string{defaultPath},
		Files: []*os.File{devNull, logFile, logFile},
		Sys:   &syscall.SysProcAttr{Setsid: true},
	})
	if err != nil {
		return fmt.Errorf("start dockerd: %w", err)
	}
	_ = proc.Release()
	return nil
}

func mount(src, dst, fs string, flags uintptr, data string) error {
	if err := syscall.Mount(src, dst, fs, flags, data); err != nil {
		return fmt.Errorf("mount %s on %s: %w", src, dst, err)
	}
	return nil
}

// reopenConsole makes /dev/console fds 0 to 2: a base image has no /dev of its own, so the kernel may have opened none.
func reopenConsole() {
	cfd, err := syscall.Open("/dev/console", syscall.O_RDWR, 0)
	if err != nil {
		return
	}
	for fd := 0; fd <= 2; fd++ {
		if fd != cfd {
			_ = syscall.Dup3(cfd, fd, 0)
		}
	}
	if cfd > 2 {
		syscall.Close(cfd)
	}
}

// ownedDir makes dir dev's and 0700.
func ownedDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chown(dir, devUID, devGID); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

func writeOwned(path, value string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(value + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Chown(devUID, devGID); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// loopbackUp sets IFF_UP on lo. The kernel's ip= configures eth0 and leaves lo down.
func loopbackUp() error {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	var req struct {
		name  [syscall.IFNAMSIZ]byte
		flags uint16
		_     [22]byte
	}
	copy(req.name[:], "lo")
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.SIOCGIFFLAGS, uintptr(unsafe.Pointer(&req))); e != 0 {
		return e
	}
	req.flags |= uint16(syscall.IFF_UP | syscall.IFF_RUNNING)
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.SIOCSIFFLAGS, uintptr(unsafe.Pointer(&req))); e != 0 {
		return e
	}
	return nil
}

func nodeEnv(s Seed) []string {
	own := []string{
		"HOME=" + devHome, "USER=dev", "LOGNAME=dev",
		"OP_CONTAINER=1",
		"OP_HOST_KEY_SHA256=" + s.HostKeySHA256,
		"OP_CHANNEL_VSOCK_PORT=" + strconv.FormatUint(uint64(s.ChannelPort), 10),
		"OP_CHANNEL_TOKEN_FILE=" + tokenFile,
	}
	if s.TZ != "" {
		own = append(own, "TZ="+s.TZ)
	}
	// The image's ENV, without a name op vm-init sets (a duplicate name is read differently by different programs)
	// and without any OP_ name: those steer the node (its channel, its mode), and only vm-init sets them.
	// PATH and LANG are defaults the image may set itself.
	set := map[string]bool{}
	for _, e := range own {
		name, _, _ := strings.Cut(e, "=")
		set[name] = true
	}
	var env []string
	for _, e := range s.Env {
		if name, _, _ := strings.Cut(e, "="); !set[name] && !strings.HasPrefix(name, "OP_") {
			env = append(env, e)
			set[name] = true
		}
	}
	for _, d := range []string{defaultPath, "LANG=C.UTF-8"} {
		if name, _, _ := strings.Cut(d, "="); !set[name] {
			env = append(env, d)
		}
	}
	return append(env, own...)
}

// supervise runs the node as dev and reaps every child until the node ends, or until a SIGTERM or SIGINT
// has made it end; then it ends what is left.
func supervise(s Seed) error {
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	node, err := os.StartProcess(nodeBin, append([]string{nodeBin}, nodeArgs...), &os.ProcAttr{
		Dir: devHome, Env: nodeEnv(s), Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
		Sys: &syscall.SysProcAttr{
			Setsid:     true,
			Credential: &syscall.Credential{Uid: devUID, Gid: devGID, Groups: []uint32{}},
		},
	})
	if err != nil {
		return fmt.Errorf("start the node: %w", err)
	}
	nodeEnded, noChildren := make(chan struct{}), make(chan struct{})
	go reap(node.Pid, nodeEnded, noChildren)
	select {
	case <-nodeEnded:
	case sig := <-signals:
		fmt.Fprintf(os.Stderr, "vm-init: %v; stopping the node\n", sig)
		_ = syscall.Kill(-node.Pid, syscall.SIGTERM)
		select {
		case <-nodeEnded:
		case <-time.After(stopWait):
		}
	}
	_ = syscall.Kill(-1, syscall.SIGTERM)
	select {
	case <-noChildren:
	case <-time.After(stopWait):
		_ = syscall.Kill(-1, syscall.SIGKILL)
	}
	return nil
}

// reap waits for every child, the orphans the kernel hands PID 1 included. It closes nodeEnded when the
// node is reaped and noChildren when, after that, none is left.
func reap(nodePid int, nodeEnded, noChildren chan struct{}) {
	ended := false
	for {
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, 0, nil)
		switch {
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.ECHILD):
			if !ended {
				close(nodeEnded)
			}
			close(noChildren)
			return
		case err != nil:
			continue
		}
		if pid == nodePid && !ended {
			ended = true
			fmt.Fprintf(os.Stderr, "vm-init: the node ended (%s)\n", exitText(ws))
			close(nodeEnded)
		}
	}
}

func exitText(ws syscall.WaitStatus) string {
	if ws.Signaled() {
		return "signal " + ws.Signal().String()
	}
	return "exit " + strconv.Itoa(ws.ExitStatus())
}

// powerOff writes what is cached to the disk and stops the VM. PID 1 must never exit: that panics the kernel.
func powerOff() {
	syscall.Sync()
	_ = syscall.Reboot(syscall.LINUX_REBOOT_CMD_POWER_OFF)
	select {}
}

// readSeedDisk mounts the seed disk read-only, reads the seed and unmounts it again: nothing in the guest
// sees it after boot, and nothing is written to the VM's persistent disk.
func readSeedDisk() (Seed, error) {
	dir := filepath.Join(stage, "seed")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return Seed{}, err
	}
	if err := mount(seedDisk, dir, "ext4", syscall.MS_RDONLY|syscall.MS_NOSUID|syscall.MS_NODEV|syscall.MS_NOEXEC, ""); err != nil {
		return Seed{}, err
	}
	seed, err := readSeed(dir)
	if uerr := syscall.Unmount(dir, 0); err == nil && uerr != nil {
		err = fmt.Errorf("unmount the seed disk: %w", uerr)
	}
	return seed, err
}
