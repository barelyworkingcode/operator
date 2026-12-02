package cloudhv

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/container"
)

// A VMM stays in the cgroup of the process that starts it, and an unprivileged process cannot move it into another
// part of the tree. So the node launches the VMs: every Linux host node listens on launchSock in the engine's 0700
// folder (the socket itself 0600), one line "start <name>", answered "ok" or "error <class> <message>".
//
// Where a VM may be launched is the host's to say, not inferred from a socket. A host whose setup ran this
// account's node as op-node.service records the slice in its marker (hostMarker, SLICE=): there a VM of the
// account is launched only by a process in that slice, the service's node, and any other launch (an op start while
// the service is stopped, a node that op start began by itself) fails with exit 5. A host that records no slice
// for the account (a development or test host) lets the process that asks launch the VM itself.
const (
	launchSock = "launch.sock"
	launchWait = bootWait + 15*time.Second
	hostMarker = "/etc/op-vm/managed"
	lineMax    = 4096
)

// Start boots the VM through the node's launcher when the node listens; otherwise it launches the VM here, which
// launch refuses on a host that keeps this account's VMs in a slice this process is not in.
func (r *Runtime) Start(ctx context.Context, name string) error {
	if _, err := r.load(name); err != nil {
		return err
	}
	sock := filepath.Join(r.dir, launchSock)
	if _, err := os.Stat(sock); errors.Is(err, os.ErrNotExist) {
		return r.launch(ctx, name)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return unavailable("start", "the node does not answer on its VM launcher %s (%v); fix: start the node (sudo systemctl start op-node.service)", sock, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(launchWait))
	if _, err := fmt.Fprintf(conn, "start %s\n", name); err != nil {
		return err
	}
	line, err := bufio.NewReader(io.LimitReader(conn, lineMax)).ReadString('\n')
	if err != nil {
		return &Error{Op: "start", Msg: "the node's VM launcher gave no answer: " + err.Error()}
	}
	line = strings.TrimSpace(line)
	if line == "ok" {
		return nil
	}
	class, msg, _ := strings.Cut(strings.TrimPrefix(line, "error "), " ")
	return launchError{msg: msg, kinds: classKinds[class]}
}

// The class of a launch error on the wire, so the caller keeps its exit code (5 for an engine that is not there).
var classKinds = map[string][]error{
	"not_installed": {container.ErrNotInstalled, container.ErrUnavailable},
	"unavailable":   {container.ErrUnavailable},
	"not_found":     {container.ErrNotFound},
	"image_missing": {container.ErrImageMissing},
}

func errorClass(err error) string {
	for _, c := range []string{"not_installed", "unavailable", "not_found", "image_missing"} {
		if errors.Is(err, classKinds[c][0]) {
			return c
		}
	}
	return "failed"
}

// launchError is an error the node's launcher reported, with the class it had there.
type launchError struct {
	msg   string
	kinds []error
}

func (e launchError) Error() string { return e.msg }
func (e launchError) Is(target error) bool {
	for _, k := range e.kinds {
		if k == target {
			return true
		}
	}
	return false
}

// ServeLaunches is the node's side: it launches the VMs other op processes start, until ctx ends or the returned
// function is called. A socket left by a node that died is replaced.
func (r *Runtime) ServeLaunches(ctx context.Context) (func(), error) {
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return nil, err
	}
	sock := filepath.Join(r.dir, launchSock)
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return nil, fmt.Errorf("listen for VM launches: %w", err)
	}
	// A node that hands over to a new one stops after the new one listens on the same path: it must unlink
	// the path only while it still names its own socket.
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	mine, serr := os.Stat(sock)
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go r.serveLaunch(ctx, c)
		}
	}()
	return func() {
		ln.Close()
		if now, err := os.Stat(sock); serr == nil && err == nil && os.SameFile(mine, now) {
			_ = os.Remove(sock)
		}
	}, nil
}

func (r *Runtime) serveLaunch(ctx context.Context, c net.Conn) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(io.LimitReader(c, lineMax)).ReadString('\n')
	if err != nil {
		return
	}
	name, ok := strings.CutPrefix(strings.TrimSpace(line), "start ")
	if !ok || !vmName.MatchString(name) {
		fmt.Fprintln(c, "error failed the launch request is not \"start <name>\"")
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	if err := r.launch(ctx, name); err != nil {
		fmt.Fprintln(c, "error "+errorClass(err)+" "+strings.ReplaceAll(err.Error(), "\n", " "))
		return
	}
	fmt.Fprintln(c, "ok")
}

// inSlice refuses a launch from a process outside the slice the host keeps this account's VMs in.
func (r *Runtime) inSlice() error {
	slice := r.host.requiredSlice()
	if slice == "" || strings.Contains(r.host.ownCgroup()+"/", "/"+slice+"/") {
		return nil
	}
	return unavailable("start", "this host runs the account's VMs in %s, from op-node.service, and this op process is outside it; fix: sudo systemctl start op-node.service, then start again", slice)
}

// hostSlice reads the host's marker: the slice when its setup installed op-node.service for this account, else "".
func hostSlice() string {
	b, err := os.ReadFile(hostMarker)
	if err != nil {
		return ""
	}
	var owner, slice string
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "USER="); ok {
			owner = v
		}
		if v, ok := strings.CutPrefix(line, "SLICE="); ok {
			slice = v
		}
	}
	if slice == "" {
		return ""
	}
	u, err := user.Lookup(owner)
	if err != nil || u.Uid != strconv.Itoa(os.Getuid()) {
		return ""
	}
	return slice
}
