package session

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/term"
)

// stopGrace is how long Stop waits after SIGTERM before it kills the group (P17).
const stopGrace = 10 * time.Second

var (
	ErrNotRunning = errors.New("the session is not running")
)

// Runner runs one session's harness (DESIGN section 5).
type Runner interface {
	// Start launches the harness and returns once its process runs. The final state is written
	// only after the process has exited and every stdout line is in out.jsonl and processed.
	// With resume, the harness continues the conversation the session's meta.json names.
	// Secrets reach the harness on descriptor 3 or in its environment.
	Start(ctx context.Context, rec *Record, a adapter.Adapter, resume bool, secrets []Secret) (Running, error)
	// StartTerminal launches the tool's terminal UI on the session's conversation, on a pty of the
	// given size. The caller has already ended the headless harness with Release.
	StartTerminal(ctx context.Context, rec *Record, a adapter.Adapter, spec TerminalSpec, secrets []Secret) (Terminal, error)
}

// terminalRing is the output a terminal session keeps for a late viewer: the last 256 KiB, in memory only.
const terminalRing = 256 << 10

type TerminalSpec struct {
	Term string
	Size term.Size
	Ring int // bytes of output to keep for late viewers; above 0 the reader starts with the terminal
}

type Running interface {
	// Deliver writes m to the harness's stdin, sets busy (state.json and events), then renames
	// inbox/<id>.json to sent/<id>.json: one step under the session's lock.
	Deliver(ctx context.Context, m Message) (Receipt, error)
	// Stop ends the harness and what it started; it returns after the final state is on disk.
	Stop(ctx context.Context, reason string) error
	// Done is closed after the final state is on disk, or after Release.
	Done() <-chan struct{}
	// Hold writes attached when the session is idle with an empty inbox, and reports whether it did.
	// From then on Deliver returns ErrAttached.
	Hold(trace string) (bool, error)
	// Cancel asks the harness to end the turn it runs and keeps the session. With wait it returns when
	// the turn has ended or CancelWait has passed. It never signals the process group.
	Cancel(ctx context.Context, by CancelBy, trace string, wait bool) (CancelResult, error)
	// Release ends the process for a switch and writes no ended state. It returns once the process is reaped.
	Release(ctx context.Context) error
}

// Terminal is the tool's terminal UI as a Running. Stop ends it with an exited state, as for a harness.
type Terminal interface {
	Running
	Pty() *term.Pty
	Viewers() *Viewers
	// Exited is closed once the tool's process is reaped.
	Exited() <-chan struct{}
	ExitCode() int
	// Stopped is true once Stop or Finish has the terminal, so its exit is not the tool's own.
	Stopped() bool
	// Finish ends a terminal whose tool exited by itself, as Stop ends one, with the given reason.
	Finish(ctx context.Context, reason string) error
}

type Receipt struct {
	ID            string
	ReceivedAt    time.Time
	Before, After State
	Unanswered    int
}

// InProcess runs each harness as a child of the node.
func InProcess(logger telemetry.Logger) Runner {
	return inProcess{logger: logger}
}

type inProcess struct {
	logger telemetry.Logger
}

// proc is one running harness. Its mu-guarded flags follow the state machine above the State constants in
// record.go (lines 31-51). Legal phases for (held, released, stopReason!="", inTurn, cancel!=nil):
//   - Live, resting  (F, F, F, F, F): Starting/Idle/NeedsYou; cold timer may run, stall off.
//   - Live, in turn  (F, F, F, T, F|T): Busy/Stalled; stall runs while Busy, cold off.
//   - Stopping       (F, F, T, F|T, F|T): Stop sets stopReason, stoppedIdle=!inTurn, calls endCancel (a racing
//     requestCancel while inTurn can re-set cancel until settleCancel/finish); !inTurn drops output, timers off.
//   - Held/releasing (T, F|T, F|T, F, F): Hold wrote Attached from Idle/NeedsYou with empty inbox; Release sets
//     released so finish skips Exited/Dead even if Stop also set stopReason.
//   - Ended          (exited, pumpDone, done closed): finish ran stopStall, endCancel, wrote Exited/Dead.
//
// held, released and stopReason are monotonic. inTurn is true iff live state is Busy or Stalled. cancel is
// non-nil only when !held && !released && inTurn, cleared only by endCancel. sendMu serializes stdin writes;
// Deliver keeps its file in inbox/ until markSent under mu, so Hold's InboxEmpty check cannot race Deliver.
type proc struct {
	rec    *Record
	a      adapter.Adapter
	logger telemetry.Logger
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	pgid   int
	group  harnessGroup

	// sendMu orders stdin writes. It is held across a write that may block, so nothing the stdout
	// pump or Stop needs may wait on it.
	sendMu sync.Mutex

	// mu is the session's lock: stdin writes, receipts and turn handling never interleave.
	mu          sync.Mutex
	inTurn      bool
	pendingEcho []byte // staged EchoUser line awaiting stdin.Write; flushed once by handle or deliverOne
	stopReason  string
	stoppedIdle bool               // Stop arrived while no turn was open
	held        bool               // Hold wrote attached: the harness takes no message and the pump moves no state
	released    bool               // Release has the harness: no ended state follows its exit
	calls       []adapter.ToolCall // tool calls the harness started and has not ended, oldest first
	cancel      *cancelState       // the cancel waiting for the turn to end; nil when none
	turnText    bool               // the open turn has streamed assistant text
	turnJoined  int32              // without ReplaysInput: messages written to the harness during the open turn; each may run as a later turn
	untaken     []untakenMsg       // with ReplaysInput: messages written to the harness that it has not replayed yet, oldest first
	takenOpen   bool               // with ReplaysInput: the harness replayed a message whose turn has not ended yet
	noticeTurn  string             // the text of the notice that started the open turn; empty when another message started or joined it
	resend      string             // a preempted notice to send again when the session next rests
	streamed    []string           // assistant text since the last turn end, cut at MaxReplyBytes+1
	streamedLen int
	stallTimer  *time.Timer
	stallGen    int // a firing from an older generation does nothing

	coldTimer *time.Timer   // fires at the cold restart due time while the session rests
	coldGen   int           // a firing from an older generation does nothing
	coldDue   time.Time     // the due time coldTimer was set for
	clearDone chan struct{} // closed by the result line of a cold restart's /clear; nil when none waits

	firstOut chan string // the first output that tells a model the tool accepts from one it refuses; nil until asked
	probed   bool
	probeMu  sync.Mutex // guards firstOut and probed

	exited   chan struct{} // the process has been reaped
	pumpDone chan struct{} // stdout has ended and every line is handled
	done     chan struct{} // the final state is on disk
	exitCode int
}

func (p *proc) Done() <-chan struct{} { return p.done }
