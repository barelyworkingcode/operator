package sessions

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"barelyworkingcode/operator/internal/agent"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/peerworkers"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/workers"
)

const (
	HostArg    = "the host name; default local"
	SessionArg = "the session name, local/name or <host>/name"
)

type SessionRow struct {
	Target    string          `json:"target"`
	Container *ContainerBrief `json:"container,omitempty"`
	session.PsRow
}

func PsRows(ctx context.Context, deps base.Deps, host, trace string) ([]SessionRow, error) {
	rows, _, err := PsHostLaunch(ctx, deps, host, trace, false)
	return rows, err
}

// PsHostLaunch lists a host's sessions and the names of the secrets its node holds, asking for the
// launch line of every row when launch is set. held is nil for a node older than this release. A
// node that does not know launch ignores it and answers rows without one.
func PsHostLaunch(ctx context.Context, deps base.Deps, host, trace string, launch bool) ([]SessionRow, []string, error) {
	var res session.PsResult
	conn, err := link.ConnectHost(ctx, deps, host, trace)
	if err != nil {
		if deps.StateDir != "" && host != hosts.Local && ctx.Err() == nil && peerGone(host, err) {
			if cleanupErr := peerworkers.Remove(deps.StateDir, host); cleanupErr != nil {
				return nil, nil, base.Failed("check the peer worker records", "%v; cannot remove peer worker %q: %v", err, host, cleanupErr)
			}
		}
		return nil, nil, err
	}
	defer conn.Close()
	if err := conn.Call(ctx, "ps", session.PsParams{Launch: launch}, &res); err != nil {
		return nil, nil, link.NodeCallError(host, fmt.Errorf("ps: %w", err))
	}
	brief, err := containerBrief(deps.StateDir, host)
	if err != nil {
		return nil, nil, base.Failed("check the peer worker records", "cannot read container for %q: %v", host, err)
	}
	rows := make([]SessionRow, len(res.Sessions))
	for i, r := range res.Sessions {
		rows[i] = SessionRow{Target: link.SessionTarget{Host: host, Name: r.Name}.String(), Container: brief, PsRow: r}
	}
	return rows, res.Held, nil
}

func containerBrief(stateDir, host string) (*ContainerBrief, error) {
	if stateDir == "" {
		return nil, nil
	}
	file, err := hosts.Load(stateDir)
	if err == nil {
		if h, ok := file.Find(host); ok {
			node := hosts.Local
			if cfg, ok, err := mesh.LoadConfig(stateDir); err == nil && ok && cfg.Name != "" {
				node = cfg.Name
			}
			return BriefOf(h, node), nil
		}
	}
	r, ok, err := peerworkers.Find(stateDir, host)
	if !ok || err != nil {
		return nil, err
	}
	return BriefOfRecord(r), nil
}

func peerGone(host string, err error) bool {
	var e *base.Error
	if !errors.As(err, &e) {
		return false
	}
	// A silent tailnet node is reported as failed, while a missing peer falls through to host lookup.
	return e.Code == base.CodeNotFound ||
		(e.Code == base.CodeFailed && strings.HasPrefix(e.Message, "node "+host+" (") && strings.Contains(e.Message, ") does not answer"))
}

// OneLine keeps a title or a line from breaking the table.
func OneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func Age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(int(d/time.Second), 0))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}

// StreamError maps the end of a stream request that gave no result.
func StreamError(err error, t link.SessionTarget) *base.Error {
	if errors.Is(err, client.ErrStreamEnded) {
		return base.Failed(psHintFor(t.Host), "the node ended the request for %s without an answer", t)
	}
	return link.NodeCallError(t.Host, err)
}

func psHintFor(host string) string {
	if host == hosts.Local {
		return "run: op ps"
	}
	return "run: op ps " + host
}

func OrUnknown(s string) string {
	if s == "" {
		return "in an unknown state"
	}
	return s
}

func NeedsYouText(t link.SessionTarget, qs []session.Question, hint string, now time.Time, q *Quoter) string {
	var b strings.Builder
	for _, qu := range qs {
		if q.Active() {
			fmt.Fprintf(&b, "%s asked %s ago:\n%s", qu.ID, Age(now.Sub(qu.AskedAt)), q.QuestionBlocks(t, qu))
			continue
		}
		fmt.Fprintf(&b, "%s asked %s ago: %s", qu.ID, Age(now.Sub(qu.AskedAt)), OneLine(qu.Question))
		if qu.Recommendation != "" {
			fmt.Fprintf(&b, " (recommended: %s)", OneLine(qu.Recommendation))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "answer with: %s\n", hint)
	return b.String()
}

func TooLargeMessage(detail string) *base.Error {
	return base.Usage("a request frame is at most 1 MiB; shorten it, or put the rest in a file the session reads itself", "%s", detail)
}

// PeerWorkerMode reads host's worker mode from node.stats on an open connection.
// Absent workers or CodeUnknownMethod means workers.Host.
func PeerWorkerMode(ctx context.Context, peer *client.Conn, host string) (workers.Mode, error) {
	var st struct {
		Workers string `json:"workers"`
	}
	if err := peer.Call(ctx, "node.stats", struct{}{}, &st); err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) && perr.Code == protocol.CodeUnknownMethod {
			return workers.Host, nil
		}
		return "", link.NodeCallError(host, fmt.Errorf("node.stats: %w", err))
	}
	if m, err := workers.Valid(st.Workers); err == nil {
		return m, nil
	}
	return workers.Host, nil
}

func LoadProjects(stateDir string) (project.File, error) {
	projects, err := project.Load(stateDir)
	if err != nil {
		return project.File{}, base.Failed("check projects.json", "%v", err)
	}
	return projects, nil
}

func CheckHost(projects project.File, place, name, dir string) error {
	if r := projects.CheckHost(place, name, dir); r != nil {
		return base.Usage(r.Hint(), "%s", r.Error())
	}
	return nil
}

func CheckProjectHost(stateDir, place, name, dir string) error {
	projects, err := LoadProjects(stateDir)
	if err != nil {
		return err
	}
	return CheckHost(projects, place, name, dir)
}

// SendPeerBrief connects to host (waiting on the tailnet) and sends brief to sessionName.
// If wrapCallErr is non-nil, conn.Call errors are passed through it.
func SendPeerBrief(ctx context.Context, deps base.Deps, host, trace, sessionName, brief string, wrapCallErr func(error) error) (session.SendResult, error) {
	var sent session.SendResult
	conn, err := link.ConnectPeerWait(ctx, deps, host, trace)
	if err != nil {
		return sent, err
	}
	defer conn.Close()
	if err := conn.Call(ctx, "send", session.SendParams{Name: sessionName, Text: brief}, &sent); err != nil {
		if wrapCallErr != nil {
			return sent, wrapCallErr(err)
		}
		return sent, err
	}
	return sent, nil
}

// RecordPeerWorker writes a peer worker's container record to peerworkers when c is non-nil.
func RecordPeerWorker(stateDir, node, host, sessionName string, c *session.WorkerContainer) error {
	if c == nil {
		return nil
	}
	record := peerworkers.Record{Host: host, Node: node, Name: c.Name, Image: c.Image, Runtime: c.Runtime, Mounts: c.Mounts}
	if err := peerworkers.Put(stateDir, record); err != nil {
		target := link.SessionTarget{Host: host, Name: sessionName}
		return base.Failed("check that the state folder is writable", "%s started, but its container could not be recorded: %v", target, err)
	}
	return nil
}

// ValidModelFlag validates --model when set. If example is non-empty, it is appended to the hint after ": ".
func ValidModelFlag(c base.Call, example string) (string, error) {
	v, ok := c.Flags["--model"]
	if !ok {
		return "", nil
	}
	if v == "" || session.ValidModel(v) != nil {
		hint := "pass one model name of letters, digits and . _ : / @ [ ] -, not starting with a dash"
		if example != "" {
			hint += ": " + example
		}
		return "", base.Usage(hint, "%q is not a model name", v)
	}
	return v, nil
}

// ResolveAgent validates name (with invalidHint when non-empty) and fetches its snapshot from the local node.
func ResolveAgent(deps base.Deps, trace, name, invalidHint string) (*agent.Snapshot, error) {
	if invalidHint != "" {
		if err := agent.ValidName(name); err != nil {
			return nil, base.Usage(invalidHint, "%q is not an agent name: %v", name, err)
		}
	}
	var res agent.ShowResult
	if err := link.CallNode(deps, hosts.Local, trace, "agent.show", agent.ShowParams{Name: name}, &res); err != nil {
		return nil, err
	}
	return &res.Snapshot, nil
}
