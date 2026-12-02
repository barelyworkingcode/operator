package node

import (
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/ls"
	"barelyworkingcode/operator/internal/cli/sessions"

	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/state"
	"barelyworkingcode/operator/internal/term"
	"barelyworkingcode/operator/internal/transport"
	"barelyworkingcode/operator/internal/workers"
)

const topRefresh = 2 * time.Second

func nodeTopVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "top",
		Summary: "show the peers, connections and sessions of this machine's node",
		Usage:   "op node top [--json]",
		Handler: nodeTop(deps),
	}
}

type topDoc struct {
	Name        string              `json:"name"`
	StartedAt   time.Time           `json:"started_at"`
	BytesIn     int64               `json:"bytes_in"`
	BytesOut    int64               `json:"bytes_out"`
	Peers       []mesh.PeerInfo     `json:"peers"`
	Connections []node.ConnInfo     `json:"connections"`
	Sessions    map[string]int      `json:"sessions"`
	Workers     string              `json:"workers"`
	Slots       *protocol.Slots     `json:"slots,omitempty"`
	Chief       *chiefpin.Status    `json:"chief,omitempty"`
	Upgrade     *node.UpgradeStatus `json:"upgrade,omitempty"`
	Mem         node.MemStats       `json:"mem"`
}

func nodeTop(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		doc, note, err := topSnapshot(context.Background(), deps, c.Trace, false)
		if err != nil {
			return base.Result{}, err
		}
		if c.JSON || !link.IsTerminal(deps.Stdout) || !term.IsTerminal(os.Stdin) {
			if note != "" {
				fmt.Fprintf(os.Stderr, "op: %s\n", note)
			}
			return base.Result{Text: topText(doc), Data: doc}, nil
		}
		return base.Result{}, topScreen(deps, c.Trace, doc, note)
	}
}

var errTopNoNode = errors.New("no node is running")

// attachOnly dials the running node and never starts one.
type attachOnly struct{ transport.Transport }

func (attachOnly) Dial(ctx context.Context) (io.ReadWriteCloser, error) {
	stateDir, err := state.Dir()
	if err != nil {
		return nil, err
	}
	conn, err := node.Dial(ctx, stateDir)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// topSnapshot asks the local node. With attach it dials the running node only and returns errTopNoNode
// when none runs. note is a problem that left part of the snapshot out.
func topSnapshot(ctx context.Context, deps base.Deps, trace string, attach bool) (doc topDoc, note string, err error) {
	var conn *client.Conn
	if attach {
		t, terr := deps.Transports(hosts.Host{Name: hosts.Local, Kind: hosts.KindLocal})
		if terr != nil {
			return doc, "", base.Failed("run: op help node top", "%v", terr)
		}
		session, serr := link.SessionEnv(deps)
		if serr != nil {
			return doc, "", serr
		}
		conn, err = client.ConnectAs(ctx, attachOnly{t}, trace, session)
		if errors.Is(err, node.ErrNotRunning) {
			return doc, "", errTopNoNode
		}
		if err != nil {
			return doc, "", base.Failed("run: op node up --foreground to see the node's own output", "%v", err)
		}
	} else if conn, err = link.ConnectLocal(ctx, deps, trace); err != nil {
		return doc, "", err
	}
	defer conn.Close()
	var stats node.StatsResult
	if err := conn.Call(ctx, "node.stats", struct{}{}, &stats); err != nil {
		return doc, "", link.NodeCallError("local", fmt.Errorf("node.stats: %w", err))
	}
	doc = topDoc{
		Name: stats.Name, StartedAt: stats.StartedAt, BytesIn: stats.BytesIn, BytesOut: stats.BytesOut,
		Peers: []mesh.PeerInfo{}, Connections: stats.Connections, Sessions: map[string]int{},
		Workers: stats.Workers, Slots: stats.Slots, Chief: stats.Chief, Upgrade: stats.Upgrade, Mem: stats.Mem,
	}
	if doc.Workers == "" {
		doc.Workers = string(workers.Host) // an older node runs workers on the host
	}
	if _, joined, err := mesh.LoadConfig(deps.StateDir); deps.StateDir != "" && err == nil && joined {
		var peers mesh.PeersResult
		if err := conn.Call(ctx, "mesh.peers", struct{}{}, &peers); err != nil {
			note = fmt.Sprintf("no peer rows: %v", err)
		} else if peers.Peers != nil {
			file, _ := hosts.Load(deps.StateDir)
			doc.Peers = mesh.VisiblePeers(peers.Peers, func(n string) bool { return hosts.KnowsPeer(file.Hosts, n) }, time.Now())
		}
	}
	var ps session.PsResult
	if err := conn.Call(ctx, "ps", struct{}{}, &ps); err != nil {
		return topDoc{}, "", link.NodeCallError("local", fmt.Errorf("ps: %w", err))
	}
	for _, r := range ps.Sessions {
		doc.Sessions[string(r.State)]++
	}
	return doc, note, nil
}

func topText(doc topDoc) string {
	var b strings.Builder
	name := doc.Name
	if name == "" {
		name = "(not joined)"
	}
	fmt.Fprintf(&b, "node %s  up %s  in %s  out %s\n", name, ls.SinceText(time.Since(doc.StartedAt)), byteText(doc.BytesIn), byteText(doc.BytesOut))

	w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "\npeers")
	for _, p := range doc.Peers {
		fmt.Fprintf(w, "  %s\t%s\n", sessions.OneLine(p.Name), p.State)
	}
	fmt.Fprintln(w, "\nconnections")
	for _, c := range doc.Connections {
		who := sessions.OneLine(c.Device)
		if c.Session != "" {
			who = strings.TrimSpace(who + " " + sessions.OneLine(c.Session))
		}
		fmt.Fprintf(w, "  %s\t%s\t%s in\t%s out\t%s\n", c.Carrier, who, byteText(c.BytesIn), byteText(c.BytesOut), ls.SinceText(time.Since(c.Since)))
	}
	fmt.Fprintln(w, "\nsessions")
	states := make([]string, 0, len(doc.Sessions))
	for s := range doc.Sessions {
		states = append(states, s)
	}
	slices.Sort(states)
	for _, s := range states {
		fmt.Fprintf(w, "  %s\t%d\n", s, doc.Sessions[s])
	}
	if u := doc.Upgrade; u != nil {
		fmt.Fprintf(w, "\nupgrade: %s %s for %d busy sessions\n", u.Version, u.State, len(u.Busy))
	}
	w.Flush()
	return b.String()
}

func byteText(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

type topResult struct {
	doc  topDoc
	note string
	err  error
}

// topScreen redraws until q, ctrl-C or a signal. The terminal is raw, so ctrl-C arrives as a key.
// Each refresh runs on its own and is cancelled on exit, so a node that hangs never holds the keys.
func topScreen(deps base.Deps, trace string, doc topDoc, status string) error {
	mode, err := term.MakeRaw(os.Stdin)
	if err != nil {
		return base.Failed("run it in a terminal, or use op node top --json", "%v", err)
	}
	defer term.Restore(os.Stdin, mode)
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	defer signal.Stop(sigs)

	quit := make(chan struct{})
	go func() {
		defer close(quit)
		buf := make([]byte, 64)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil || strings.ContainsAny(string(buf[:n]), "qQ\x03") {
				return
			}
		}
	}()

	var (
		results = make(chan topResult, 1)
		busy    bool
	)
	screen, stop := context.WithCancel(context.Background())
	defer stop()
	tick := time.NewTicker(topRefresh)
	defer tick.Stop()
	for {
		draw(deps, topText(doc), status)
		select {
		case <-quit:
			fmt.Fprint(deps.Stdout, "\r\n")
			return nil
		case <-sigs:
			fmt.Fprint(deps.Stdout, "\r\n")
			return nil
		case r := <-results:
			busy = false
			switch {
			case errors.Is(r.err, errTopNoNode):
				status = "no node is running"
			case r.err != nil:
				status = "the node does not answer: " + sessions.OneLine(r.err.Error())
			default:
				doc, status = r.doc, sessions.OneLine(r.note)
			}
		case <-tick.C:
			if busy {
				continue
			}
			busy = true
			go func() {
				ctx, cancel := context.WithTimeout(screen, 2*topRefresh)
				defer cancel()
				defer func() {
					if p := recover(); p != nil {
						results <- topResult{err: fmt.Errorf("refresh failed: %v", p)}
					}
				}()
				d, note, err := topSnapshot(ctx, deps, trace, true)
				results <- topResult{d, note, err}
			}()
		}
	}
}

func draw(deps base.Deps, text, status string) {
	if status != "" {
		text += "\n" + status + "\n"
	}
	fmt.Fprint(deps.Stdout, "\x1b[H\x1b[2J"+strings.ReplaceAll(text+"\nq quits\n", "\n", "\r\n"))
}
