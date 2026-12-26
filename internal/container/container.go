package container

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/driver"
)

var (
	ErrUnavailable = errors.New("Docker is not running")
	ErrNotFound    = errors.New("not found")
	// ErrNotInstalled matches a runtime whose binary is missing: the fix is to install, not to start.
	ErrNotInstalled = errors.New("container runtime not installed")
	// ErrUnknownRuntime is a runtime name op does not drive.
	ErrUnknownRuntime = errors.New("unknown container runtime")
	// ErrRetiredRuntime is the name of an engine op once compiled in; it also matches ErrUnknownRuntime.
	ErrRetiredRuntime = errors.New("engine was removed from op")
	// ErrImageMissing is Create on an image the engine does not hold. No adapter fetches one.
	ErrImageMissing = errors.New("image not built")
)

type kindError struct {
	msg   string
	kinds []error
}

func (e kindError) Error() string        { return e.msg }
func (e kindError) Is(target error) bool { return slices.Contains(e.kinds, target) }

// Unavailable returns an error wrapping ErrUnavailable with msg.
func Unavailable(msg string) error {
	return kindError{msg: msg, kinds: []error{ErrUnavailable}}
}

// NotInstalledWith returns an error matching ErrNotInstalled and ErrUnavailable with msg.
func NotInstalledWith(msg string) error {
	return kindError{msg: msg, kinds: []error{ErrNotInstalled, ErrUnavailable}}
}

// ImageMissing is the error of Create for an image the engine lacks. It matches ErrImageMissing.
func ImageMissing(ref string) error {
	return kindError{msg: fmt.Sprintf("image %s is not built", ref), kinds: []error{ErrImageMissing}}
}

// Retired reports whether name is an engine op no longer compiles in. A hosts.json row may still name one.
func Retired(name string) bool { return name == "docker" || name == "cloudhv" }

// Valid reports whether name is a runtime op can drive: driver:<name>.
func Valid(name string) bool {
	_, ok := driver.ParseEngine(name)
	return ok
}

// Isolation is how an engine separates a container from the host.
type Isolation string

const (
	IsolationSharedKernel Isolation = "shared-kernel"
	IsolationVM           Isolation = "vm"
)

// IsolationRank orders runtimes by the isolation they report.
func IsolationRank(rt Runtime) int {
	switch rt.Capabilities().Isolation {
	case IsolationVM:
		return 1
	default:
		return 0
	}
}

// Capabilities says what an engine can honour. A spec field it cannot honour is not applied.
type Capabilities struct {
	Isolation     Isolation
	Exec          bool // Exec works on a running container
	UserFromImage bool // the image's USER is honoured
	MemoryCap     bool
	PidsLimit     bool
	NoNewPrivs    bool
	// BindOwnership: the guest user and ownership of a bind mount are honoured.
	BindOwnership bool
	Storage       Storage
	// DriverManagedImage is true when the runtime manages its own base images and op skips Containerfile generation.
	DriverManagedImage bool
}

// Storage is where an engine keeps a worker's cache and history.
type Storage string

const (
	StorageNone   Storage = ""       // no host mount: the guest's own disk keeps them, and they go with it
	StorageVolume Storage = "volume" // named volumes the engine holds
	StorageFolder Storage = "folder" // folders under op's state folder, bind-mounted
)

// Net is the network a container gets.
type Net string

const (
	NetOutbound Net = ""     // the engine's default: outbound traffic allowed
	NetNone     Net = "none" // no network
)

// NotInstalled is the error for a missing runtime binary. It matches ErrNotInstalled and ErrUnavailable.
func NotInstalled(bin string) error {
	return NotInstalledWith(fmt.Sprintf("%v: the %s binary is not on PATH", ErrUnavailable, bin))
}

// Resolver returns the runtime of that name.
// A name op does not drive wraps ErrUnknownRuntime.
type Resolver func(name string) (Runtime, error)

// Advice picks a hint sentence or command a runtime words in its own tool's terms.
type Advice int

const (
	AdviceStart           Advice = iota // the runtime is installed but does not answer: a whole sentence
	AdviceInstall                       // the runtime is not installed: a whole sentence
	AdviceRemoveContainer               // a bare command that removes the container named by arg
	AdviceRemoveVolume                  // a bare command that removes the volume named by arg
	AdviceListImages                    // a bare command that lists images
)

// ProjectLabel marks a container made for a project; its value is the project name.
const ProjectLabel = "com.barelyworkingcode.op.project"

// TopicLabel marks a worker container that serves one topic; its value is the topic id.
// NodeLabel names the node that made it.
const (
	TopicLabel = "com.barelyworkingcode.op.topic"
	NodeLabel  = "com.barelyworkingcode.op.node"
)

const (
	RecipeLabel = "com.barelyworkingcode.op.recipe"
	BuiltLabel  = "com.barelyworkingcode.op.built"
	// NodeIDLabel is the id of the node that made a container or volume (not a secret: hello returns it).
	// The sweep removes only what carries its own node's id.
	NodeIDLabel = "com.barelyworkingcode.op.node-id"
	// BuiltByLabel is the id of the node that built an image. It is not NodeIDLabel because an engine
	// copies an image's labels into every container made from it, and a container's own node-id must
	// never be one it inherited.
	BuiltByLabel = "com.barelyworkingcode.op.built-by"
	// TemplateLabel is on an image; its value is the template name.
	TemplateLabel = "com.barelyworkingcode.op.template"
	// TestRunLabel marks a disposable test container made by optest.
	TestRunLabel = "com.barelyworkingcode.op.test-run"
)

// VolumeLabelKey and VolumeLabelValue mark a volume op created. op reuses and
// removes only volumes that carry it.
const (
	VolumeLabelKey   = "com.barelyworkingcode.op"
	VolumeLabelValue = "1"
)

type VolumeState int

const (
	VolumeAbsent VolumeState = iota
	VolumeOurs
	VolumeForeign
)

type Mount struct {
	Source   string // absolute host path, or a volume name when Volume is true
	Target   string // absolute path in the container
	ReadOnly bool
	Volume   bool
}

type CreateSpec struct {
	Name   string
	Image  string
	CPUs   int    // 0: runtime default
	Memory string // "4g"; "": runtime default
	Mounts []Mount
	Init   bool // run with the runtime's init; the image's own command is the main process

	Labels     map[string]string
	AutoRemove bool     // the runtime removes the container when its main process exits
	CapDropAll bool     // drop every Linux capability
	NoNewPrivs bool     // no process gains privileges through setuid or file capabilities
	PidsLimit  int      // 0: runtime default
	Cmd        []string // follows the image; with Init, replaces the image's own command
	Net        Net      // "" is NetOutbound
	TZ         string   // the zone name the container sets as $TZ; "" sets none. Never a secret.
	HostKeySum string   // hex SHA-256 of the container's host key, set as OP_HOST_KEY_SHA256; "" sets none. Never a secret.
}

type ExecSpec struct {
	Args           []string
	User, Dir      string
	EnvNames       []string // passed by name only; the runtime inherits each value from op's environment
	Interactive    bool
	TTY            bool
	Stdin          io.Reader
	Stdout, Stderr io.Writer
}

// OpenSpec names the process a channel talks to: what Exec carries for the node pipe.
type OpenSpec struct {
	Args      []string // the command, run as it is
	User, Dir string
}

// Channel is the byte stream to that process. Read returns io.EOF when it ends; Exit then gives
// its exit code and the first line of its stderr, and blocks until it has ended.
type Channel interface {
	io.ReadWriteCloser
	Exit() (code int, stderr string, err error)
}

type BuildSpec struct {
	ContextDir, File, Tag string
	Labels                map[string]string
	Output                io.Writer
	NoCache               bool // build every layer again
}

// EnvBuildSpec describes a declarative project environment image built by an external driver.
type EnvBuildSpec struct {
	Name       string            // project key
	Ref        string            // target image ref, e.g. "op-env-<name>:<hash>"
	Hash       string            // 12-hex spec hash
	OS         string            // target guest OS: "linux" or "darwin"
	Arch       string            // target guest arch: "amd64" or "arm64"
	OpBin      string            // host path to the op binary to bake into the image
	BaseLinux  string            // Linux base image ref
	BaseMacOS  string            // macOS base VM image name
	Tools      map[string]string // mise tool -> version map
	SetupLinux []string          // Linux setup commands
	SetupMacOS []string          // macOS setup commands
}

// EnvBuilder is implemented by runtimes whose driver supports the build verb (info.build == true).
type EnvBuilder interface {
	SupportsBuild() bool
	BuildEnv(ctx context.Context, spec EnvBuildSpec) (image string, err error)
}

type Container struct {
	Name, Image, State string // State: "running" or "stopped"
	CPUs               int
	MemoryLimitBytes   int64
	Labels             map[string]string
}

type Usage struct {
	Name                              string
	CPUUsedSeconds                    float64
	MemoryUsedBytes, MemoryLimitBytes int64
}

type Runtime interface {
	Name() string
	Capabilities() Capabilities
	Check(ctx context.Context) error // nil, or an error wrapping ErrUnavailable
	// Arch is the architecture images and the guest op must have: "arm64" or "amd64".
	Arch(ctx context.Context) (string, error)
	Advice(a Advice, arg string) string
	// List and Usage look only at the given names. Usage covers running containers;
	// a stopped or absent name has no row.
	List(ctx context.Context, names []string) ([]Container, error)
	Usage(ctx context.Context, names []string) ([]Usage, error)
	Inspect(ctx context.Context, name string) (Container, error) // ErrNotFound
	// Create never fetches an image: a missing one is ErrImageMissing.
	Create(ctx context.Context, spec CreateSpec) error
	Start(ctx context.Context, name string) error // returns once the container is running
	Stop(ctx context.Context, name string) error
	Exec(ctx context.Context, name string, spec ExecSpec) (exitCode int, err error)
	// Open starts spec's process in the running container and returns the stream to it.
	// The channel lives as long as ctx.
	Open(ctx context.Context, name string, spec OpenSpec) (Channel, error)
	Destroy(ctx context.Context, name string) error
	Build(ctx context.Context, spec BuildSpec) error
	ImageExists(ctx context.Context, ref string) (bool, error)
	ImageLabels(ctx context.Context, ref string) (map[string]string, error) // ErrNotFound
	ImageRefs(ctx context.Context) ([]string, error)
	RemoveImage(ctx context.Context, ref string) error // ErrNotFound
	Volume(ctx context.Context, name string) (VolumeState, error)
	// CreateVolume labels the volume with VolumeLabelKey and labels, so Volume can tell it from one op did not make.
	CreateVolume(ctx context.Context, name string, labels map[string]string) error
	RemoveVolume(ctx context.Context, name string) error
}

// Inventory lists what an engine holds, for the sweep. A runtime that cannot list does not implement it.
type Inventory interface {
	// Containers lists every container that has the label key, any state; "" lists every container.
	Containers(ctx context.Context, label string) ([]Held, error)
	Volumes(ctx context.Context) ([]HeldVolume, error)
	// Images lists every image, dangling ones included.
	Images(ctx context.Context) ([]HeldImage, error)
	// RemoveImageID removes an image by id. It refuses an image in use and returns ErrNotFound for a gone one.
	RemoveImageID(ctx context.Context, id string) error
}

// DiskUser reports the disk an engine holds per object. A runtime that cannot measure does not implement it.
type DiskUser interface {
	DiskHeld(ctx context.Context) (DiskHeld, error)
}

type DiskHeld struct {
	Containers map[string]int64 // container name -> writable layer bytes
	Volumes    map[string]int64 // volume name -> bytes
	Images     map[string]int64 // image id "sha256:<64 hex>" -> unique bytes
}

type Held struct {
	Name, Image, State string // State as the engine words it: "exited", "running", "created", …
	Labels             map[string]string
	FinishedAt         time.Time
	Mounts             []string // volume names it mounts
}

type HeldVolume struct {
	Name      string
	Labels    map[string]string
	CreatedAt time.Time
}

type HeldImage struct {
	ID     string
	Refs   []string // empty when dangling
	Labels map[string]string
}

const stderrKeep = 1024

// OpenWithExec is Open for an engine whose Exec carries stdin and stdout: it runs spec through rt.Exec
// with two pipes. The channel ends with ctx.
func OpenWithExec(ctx context.Context, rt Runtime, name string, spec OpenSpec) (Channel, error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("open %s stdin: %w", name, err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, fmt.Errorf("open %s stdout: %w", name, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	ch := &execChannel{stdin: inW, stdout: outR, cancel: cancel, done: make(chan struct{})}
	go func() {
		ch.code, ch.err = rt.Exec(ctx, name, ExecSpec{
			Args: spec.Args, User: spec.User, Dir: spec.Dir, Interactive: true,
			Stdin: inR, Stdout: outW, Stderr: &ch.stderr,
		})
		// Our copies of the child's ends: closing outW is what ends the reader.
		inR.Close()
		outW.Close()
		close(ch.done)
	}()
	return ch, nil
}

type execChannel struct {
	stdin  *os.File
	stdout *os.File
	cancel context.CancelFunc
	done   chan struct{} // closed when Exec has returned; code, err and stderr are set before

	code   int
	err    error
	stderr keepWriter

	closeOnce sync.Once
}

func (c *execChannel) Read(b []byte) (int, error)  { return c.stdout.Read(b) }
func (c *execChannel) Write(b []byte) (int, error) { return c.stdin.Write(b) }

// Close ends stdin, which makes the process finish, then waits for it.
func (c *execChannel) Close() error {
	c.closeOnce.Do(func() {
		_ = c.stdin.Close()
		<-c.done
		_ = c.stdout.Close()
		c.cancel()
	})
	return nil
}

func (c *execChannel) Exit() (int, string, error) {
	<-c.done
	line, _, _ := strings.Cut(c.stderr.String(), "\n")
	return c.code, strings.TrimSpace(line), c.err
}

type keepWriter struct {
	mu  sync.Mutex
	buf []byte
}

func (k *keepWriter) Write(b []byte) (int, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if room := stderrKeep - len(k.buf); room > 0 {
		k.buf = append(k.buf, b[:min(room, len(b))]...)
	}
	return len(b), nil
}

func (k *keepWriter) String() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(k.buf), ""))
}

const (
	drainWait  = 5 * time.Second
	answerWait = 10 * time.Second
	lineMax    = 256
)

// NewToken returns a 32-byte random hex-encoded channel token.
func NewToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// NewConnChannel wraps a connected stream as a Channel. Close ends the outbound stream
// so the peer exits, drains remaining input up to 5s, then closes the connection.
func NewConnChannel(c net.Conn) Channel { return &connChannel{conn: c} }

type connChannel struct {
	conn net.Conn
	once sync.Once
}

func (c *connChannel) Read(b []byte) (int, error)  { return c.conn.Read(b) }
func (c *connChannel) Write(b []byte) (int, error) { return c.conn.Write(b) }

func (c *connChannel) Close() error {
	c.once.Do(func() {
		if cw, ok := c.conn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(drainWait))
		_, _ = io.Copy(io.Discard, c.conn)
		_ = c.conn.Close()
	})
	return nil
}

func (c *connChannel) Exit() (int, string, error) { return 0, "", nil }

// ReadLine reads one newline-terminated line a byte at a time so trailing bytes remain unread.
func ReadLine(r io.Reader) (string, error) {
	var line strings.Builder
	one := make([]byte, 1)
	for line.Len() <= lineMax {
		if _, err := io.ReadFull(r, one); err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("closed without an answer")
			}
			return "", err
		}
		if one[0] == '\n' {
			return line.String(), nil
		}
		line.WriteByte(one[0])
	}
	return "", errors.New("the answer is too long")
}

// ExchangeToken sends token and reads the "ok <next>" response from the channel.
func ExchangeToken(rw io.ReadWriter, token string) (string, error) {
	if _, err := io.WriteString(rw, token+"\n"); err != nil {
		return "", err
	}
	line, err := ReadLine(rw)
	if err != nil {
		return "", fmt.Errorf("the node did not answer on its channel: %w", err)
	}
	next, ok := strings.CutPrefix(line, "ok ")
	if !ok || next == "" {
		return "", errors.New("the channel answer is not ok")
	}
	return next, nil
}

// DialConn dials network/addr and runs handshake under a 10s deadline.
func DialConn(ctx context.Context, network, addr string, handshake func(io.ReadWriter) (string, error)) (net.Conn, string, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, network, addr)
	if err != nil {
		return nil, "", err
	}
	_ = conn.SetDeadline(time.Now().Add(answerWait))
	next, err := handshake(conn)
	if err != nil {
		conn.Close()
		return nil, "", err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, next, nil
}

// DialWithRetry retries dial until it succeeds, ctx is cancelled, or wait elapses.
func DialWithRetry(ctx context.Context, wait, minStep, maxStep time.Duration, dial func(context.Context) (net.Conn, string, error)) (net.Conn, string, error) {
	deadline := time.Now().Add(wait)
	pause := minStep
	for {
		conn, next, err := dial(ctx)
		if err == nil {
			return conn, next, nil
		}
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, "", err
		}
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case <-time.After(pause):
		}
		pause = min(2*pause, maxStep)
	}
}

// RetiredEngine is the error for the name of a retired engine. It matches ErrRetiredRuntime and ErrUnknownRuntime.
func RetiredEngine(name string) error {
	return kindError{
		msg:   fmt.Sprintf("engine %q was removed from op; use driver:%s", name, name),
		kinds: []error{ErrRetiredRuntime, ErrUnknownRuntime},
	}
}
