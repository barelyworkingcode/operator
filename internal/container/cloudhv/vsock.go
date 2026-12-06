package cloudhv

import (
	"context"
	"os"
	"strings"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/vminit"
)

// Open connects to the node in the VM over the VMM's vsock socket. spec names the process `op node pipe`
// would be; the channel is that pipe. The token the next channel presents is kept in the VM's 0600 token
// file, under a lock, because op processes other than the one that started the VM open channels too.
// The wait for a VM that has only just booted is DialChannel's: it retries until the node answers.
func (r *Runtime) Open(ctx context.Context, name string, _ container.OpenSpec) (container.Channel, error) {
	if _, err := r.load(name); err != nil {
		return nil, err
	}
	if !r.alive(name) {
		return nil, &Error{Op: "open", Msg: "VM " + name + " is not running"}
	}
	unlock, err := lockFile(r.file(name, "token.lock"))
	if err != nil {
		return nil, err
	}
	defer unlock()
	b, err := os.ReadFile(r.file(name, "token"))
	if err != nil {
		return nil, &Error{Op: "open", Msg: "the channel token of " + name + " is not readable: " + err.Error()}
	}
	conn, next, err := vminit.DialChannel(ctx, r.file(name, "vsock.sock"), channelPort, strings.TrimSpace(string(b)))
	if err != nil {
		return nil, &Error{Op: "open", Msg: err.Error()}
	}
	// The node has spent the token: losing the next one closes the channel of this boot for good.
	if err := atomicfile.Write(r.file(name, "token"), []byte(next+"\n"), 0o600); err != nil {
		conn.Close()
		return nil, err
	}
	return container.NewConnChannel(conn), nil
}
