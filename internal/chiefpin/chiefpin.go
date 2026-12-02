// Package chiefpin holds the chief's configuration on a joined follower node, and refuses
// local edits of that configuration while a copy is held. It is a leaf so the stores can call Guard.
package chiefpin

import (
	"fmt"
	"sync/atomic"

	"barelyworkingcode/operator/internal/protocol"
)

var (
	containerNode atomic.Bool
	changed       atomic.Bool
	onChange      atomic.Pointer[func()]
)

// SetOnChange gives the node process the call that tells its peers a bundle file changed. Without it, Changed
// only marks the process.
func SetOnChange(f func()) { onChange.Store(&f) }

// Changed is called after a write of a file the bundle carries. The node process nudges its peers; any other
// process is marked, so its caller can ask the local node to nudge once the verb has succeeded.
func Changed() {
	if f := onChange.Load(); f != nil {
		(*f)()
		return
	}
	changed.Store(true)
}

// ChangedInProcess reports that Changed marked this process.
func ChangedInProcess() bool { return changed.Load() }

// SetContainerNode marks a node run with --end-with-session: it runs what its start frame carries and
// never takes a chief's configuration.
func SetContainerNode(v bool) { containerNode.Store(v) }

// IsContainerNode reports whether this process is a container node (--end-with-session).
func IsContainerNode() bool { return containerNode.Load() }

// Pinned reports that this node holds a copy of a chief's configuration, and which node the
// copy came from. A container node is never pinned.
func Pinned(stateDir string) (chief string, ok bool, err error) {
	if IsContainerNode() {
		return "", false, nil
	}
	b, _ := snapshot()
	if b == nil || b.Rev == "" {
		return "", false, nil
	}
	return b.Chief, true, nil
}

// Waiting is the error a session start gets on a follower node that holds no copy yet; nil otherwise.
func Waiting(stateDir string) error {
	if IsContainerNode() {
		return nil
	}
	why, ok := Looking(stateDir)
	if !ok {
		b, _ := snapshot()
		if b == nil || b.Rev != "" || b.Waiting == "" {
			return nil
		}
		why = b.Waiting
	}
	return WaitError(why)
}

// WaitError is the answer a session start gets while this node waits for a chief node, and why.
func WaitError(why string) error {
	return &protocol.Error{Code: protocol.CodeFailed, Message: "this node waits for a chief node: " + why, Hint: "run: op node top"}
}

// ManagedError is what a write to pulled configuration returns on a node that holds a copy.
type ManagedError struct{ Chief string }

func (e *ManagedError) Error() string {
	return fmt.Sprintf("this node takes its configuration from the chief node %s; edit it on %[1]s", e.Chief)
}

// Guard returns *ManagedError when the node holds a copy.
func Guard(stateDir string) error {
	chief, ok, err := Pinned(stateDir)
	if err != nil {
		return err
	}
	if ok {
		return &ManagedError{Chief: chief}
	}
	return nil
}
