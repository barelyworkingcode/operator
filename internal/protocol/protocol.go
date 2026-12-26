package protocol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	MaxFrameBytes = 1 << 20  // one line, newline excluded
	MaxDataBytes  = 64 << 10 // raw bytes in one data frame
	MaxIDLength   = 64
)

const (
	TypeRequest  = "request"
	TypeResponse = "response"
	TypeError    = "error"
	TypeEvent    = "event"
	TypeData     = "data"
	TypeControl  = "control"
	TypeEnd      = "end"
	TypeCancel   = "cancel"
)

const (
	CodeHelloRequired  = "hello_required"
	CodeCallerOutdated = "caller_outdated"
	CodeCallerForbid   = "caller_forbidden"
	CodeForbidden      = "forbidden"
	CodeLoginNeeded    = "login_needed"
	CodeDuplicateID    = "duplicate_id"
	CodeUnknownMethod  = "unknown_method"
	CodeBadParams      = "bad_params"
	CodeBadFrame       = "bad_frame"
	CodeFrameTooLarge  = "frame_too_large"
	CodeCancelled      = "cancelled"
	CodeFailed         = "failed"
	CodeNotFound       = "not_found"
	CodeExists         = "exists"
	CodeUnknownModel   = "unknown_model"

	CodeSessionExited  = "session_exited"
	CodeTopicElsewhere = "topic_elsewhere"
	CodeSessionDead    = "session_dead"

	CodeSessionRunning = "session_running"
	CodeTimedOut       = "timed_out"
	CodeWorkerLimit    = "worker_limit"
)

type Frame struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Method  string          `json:"method,omitempty"`
	Trace   string          `json:"trace,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
	Event   json.RawMessage `json:"event,omitempty"`
	Data    []byte          `json:"data,omitempty"`
	Control json.RawMessage `json:"control,omitempty"`
}

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
	// Node names the node that can answer, set with CodeTopicElsewhere.
	Node string `json:"node,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

type Hello struct {
	Version
	OpVersion string `json:"op_version"`
	Commit    string `json:"commit"`
	Session   string `json:"session,omitempty"`
	Role      string `json:"role,omitempty"`
	Node      string `json:"node,omitempty"`
	// Lead is stamped by the forwarding node when the caller leads a topic there; believed only from a peer chief.
	Lead bool `json:"lead,omitempty"`
	// Topic is stamped by the forwarding node: the open topic it bound the calling worker to. Believed only
	// from a peer's worker stamp.
	Topic string `json:"topic,omitempty"`
	// Shell is stamped by the forwarding node from Caller.ShellStarter; believed only when the same hello's
	// stamped role is chief. An older node ignores it.
	Shell string `json:"shell,omitempty"`
	// ChiefNode is stamped by the forwarding node when it is the chief node (not a container node, holds a live
	// root chief) and the caller is its chief or console, not a lead. An older node ignores it.
	ChiefNode bool `json:"chief_node,omitempty"`
	// Channel names the door a non-session caller came in by; "" is the CLI. Only the page sets it.
	Channel string `json:"channel,omitempty"`
	// Credential is an owner's login or the page's credential. It goes only to this machine's node.
	Credential string `json:"credential,omitempty"`
	// Token is the live token of the calling session's launch (OP_TOKEN). It goes only to this machine's node,
	// and a node ignores it from a tailnet peer.
	Token string `json:"token,omitempty"`
}

type HelloResult struct {
	Version
	OpVersion string `json:"op_version"`
	Commit    string `json:"commit"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	Path      string `json:"path"`
	Caller    Caller `json:"caller"`
	// Boot is the 16-hex id of the node run; a credential is good only in the run that minted it.
	Boot string `json:"boot,omitempty"`
	// NodeID is the node's 32-hex id.
	NodeID string `json:"node_id,omitempty"`
	Name   string `json:"name,omitempty"`
	// Roles are the services this node runs for the owner: "notify" while its notifier runs,
	// "page" while its page channel runs, "chief" while it holds a live chief session.
	Roles []string `json:"roles,omitempty"`
	// OwnerLoginSet says whether the node has an owner_login, never what it is. Absent on a node with no mesh.json.
	OwnerLoginSet *bool `json:"owner_login_set,omitempty"`
	// Containers are the tailnet names of the node's container rows in its hosts.json.
	Containers []string `json:"containers,omitempty"`
	// ContainerKinds maps a container's tailnet name to container or vm, where the node knows it.
	ContainerKinds map[string]string `json:"container_kinds,omitempty"`
}

// ContainsWrapperMarker is true when text holds an op wrapper tag, opening or closing, in any case.
// The broker refuses such a body: the sender removes the marker.
func ContainsWrapperMarker(text string) bool {
	lower := strings.ToLower(text)
	for _, m := range []string{"<op-directive", "<op-message", "</op-directive", "</op-message"} {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

const (
	RoleOperator = "operator"
	RoleChief    = "chief"
	RoleWorker   = "worker"
)

// NodeRoleChief is the hello role of a node that holds a live chief session.
const NodeRoleChief = "chief"

const CarrierTailnet = "tailnet"

// ChannelPage marks a caller that is the owner's own page, reached over loopback with its key.
const ChannelPage = "page"

// NodeUnknown is the Caller.Node of a session name the node does not hold.
const NodeUnknown = "unknown"

type Caller struct {
	Carrier string `json:"carrier"`
	Role    string `json:"role"`
	Session string `json:"session,omitempty"`
	Node    string `json:"node,omitempty"`
	Channel string `json:"channel,omitempty"`
	// GUID is the guid of the session the node holds under the caller's name; Proof is `login`, `page` or `peer`. Both are empty with none.
	GUID  string `json:"guid,omitempty"`
	Proof string `json:"proof,omitempty"`

	Device string   `json:"device,omitempty"`
	Login  string   `json:"login,omitempty"`
	Tags   []string `json:"tags,omitempty"`

	// DeviceID is the tailnet's stable id of Device, from WhoIs; never read from the wire.
	DeviceID string `json:"-"`

	// Human is true when the call came from the human: a login, the page credential, or a peer's operator stamp.
	// Internal marks a call the node makes for itself. Neither is ever read from the wire.
	Human    bool `json:"-"`
	Internal bool `json:"-"`
	// Lead is set by authz for a local topic lead or from a peer chief stamp; reported in HelloResult.Caller and never trusted from an inbound request.
	Lead bool `json:"lead,omitempty"`
	// Topic is set by authz from a peer worker stamp; never read from the wire.
	Topic string `json:"-"`
	// ShellStarter is set by the node when the caller runs in a chief-started shell: locally the shell's
	// StartedBy, over the tailnet the shell stamp of a peer chief hello. It is the audit name and the starter a nested chief-shell start passes on; no authorization decision reads it.
	ShellStarter string `json:"-"`
	// ChiefNode is set by authz from a peer's chief_node stamp only; never read from the wire.
	ChiefNode bool `json:"-"`
	// OwnerRelay is set only at the node that minted a peer login, for a host node's no-session caller whose hello carried
	// that login from the device it was minted for. Never on the wire.
	OwnerRelay bool `json:"-"`
}

// Remote is true for a caller on another node, over the tailnet. Code that acts on where a call came from,
// such as secret delivery and topic routing, uses it.
func (c Caller) Remote() bool { return c.Carrier == CarrierTailnet }

// TagWorker is the tailnet tag of a worker container's or VM's node. Receivers cap a device with it at worker.
const TagWorker = "tag:op-worker"

// TagChief is the tailnet tag of the chief node.
const TagChief = "tag:op-chief"

// TagHost is the tailnet tag of a host node.
const TagHost = "tag:op"

// TagHuman is the tailnet tag of the owner's client devices (the native app). It is never a node and holds no role.
const TagHuman = "tag:op-human"

// WorkerNode is true for a tailnet caller whose device carries TagWorker.
func (c Caller) WorkerNode() bool {
	return c.Carrier == CarrierTailnet && slices.Contains(c.Tags, TagWorker)
}

// ChiefDevice is true for a tailnet caller whose device carries TagChief.
func (c Caller) ChiefDevice() bool {
	return c.Carrier == CarrierTailnet && slices.Contains(c.Tags, TagChief)
}

// HostNode is true for a tailnet caller whose device carries exactly TagHost and no other tag: a pinned host node.
func (c Caller) HostNode() bool {
	return c.Carrier == CarrierTailnet && len(c.Tags) == 1 && c.Tags[0] == TagHost
}

// Privileged is true for the chief and for the human: the callers that reach the operator class.
func (c Caller) Privileged() bool { return c.Role == RoleChief || c.Human }

var sessionName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// ValidSessionName is the rule of session.ValidName, which serve cannot import.
func ValidSessionName(name string) bool { return sessionName.MatchString(name) }

// ShellParams are the params of the shell method. Empty Argv means the login shell of the node's host.
// Cols and Rows size the pty and are read only with TTY.
type ShellParams struct {
	Argv []string `json:"argv"`
	TTY  bool     `json:"tty"`
	Cols int      `json:"cols,omitempty"`
	Rows int      `json:"rows,omitempty"`
}

// ShellEnd is the result of shell: the exit code of the process, or 128 plus the signal that ended it.
type ShellEnd struct {
	Exit int `json:"exit"`
}

// Kinds of shell control frame.
const (
	ShellControlStderr = "stderr" // node to caller: Data is stderr bytes; sent only without a tty
	ShellControlResize = "resize" // caller to node: Cols and Rows of the caller's terminal; read only with a tty
)

// ShellControl is the control frame of shell.
type ShellControl struct {
	Kind string `json:"kind"`
	Data []byte `json:"data,omitempty"`
	Cols int    `json:"cols,omitempty"`
	Rows int    `json:"rows,omitempty"`
}
