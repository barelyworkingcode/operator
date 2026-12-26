package session

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	NoticeCatchup = "catchup"

	digestLineRunes = 80
	// digestWithin bounds the peer questions of one digest; a peer that does not answer is unreachable.
	digestWithin = 10 * time.Second
)

// PeerView is what the node knows of one peer: its sessions when it answers, else when it was last seen.
type PeerView struct {
	Node      string
	Reachable bool
	LastSeen  *time.Time
	Sessions  []PsRow
}

// PeerSource lists the peers with their sessions. Without one, the digest covers this node only.
type PeerSource interface {
	PeerSessions(ctx context.Context) []PeerView
}

// SetPeers gives the digest its peers; the mesh service is the source on a node that joined a tailnet.
func (m *Manager) SetPeers(src PeerSource) {
	m.notices.mu.Lock()
	m.notices.peers = src
	m.notices.mu.Unlock()
}

type digestRow struct {
	node, name string
	state      State
	since      time.Time
	lastLine   string
	cacheLeft  *time.Duration
}

type downPeer struct {
	node  string
	since time.Time
}

// fleet is every session the chief's node can see at one moment, and the peers it cannot.
type fleet struct {
	rows []digestRow
	down []downPeer
}

// fleet reads the local sessions and the peers' ps rows. The root chief and ended sessions are left out; topic PMs count.
func (m *Manager) fleet(ctx context.Context, now time.Time) fleet {
	var f fleet
	if recs, err := m.List(); err == nil {
		for _, rec := range recs {
			meta, st := rec.Meta(), rec.Status()
			if isRootChief(meta) || isTerminalSession(rec) || st.State.Ended() {
				continue
			}
			row := digestRow{node: "local", name: rec.Name(), state: st.State, since: st.Since, lastLine: st.LastLine}
			if tier := cacheTier(st); tier != "" {
				left := st.Cache.At.Add(tierTTL(tier)).Sub(now)
				row.cacheLeft = &left
			}
			f.rows = append(f.rows, row)
		}
	}
	m.notices.mu.Lock()
	src := m.notices.peers
	m.notices.mu.Unlock()
	if src == nil {
		return f
	}
	seen := map[string]bool{}
	for _, p := range src.PeerSessions(ctx) {
		seen[p.Node] = true
		if p.Reachable {
			m.notices.mu.Lock()
			delete(m.notices.downSince, p.Node)
			m.notices.mu.Unlock()
			for _, r := range p.Sessions {
				if r.Role == SessionRoleChief || r.Terminal || r.State.Ended() {
					continue
				}
				row := digestRow{node: p.Node, name: r.Name, state: r.State, since: r.Since, lastLine: r.LastLine}
				if r.Cache != nil && r.Cache.ExpiresAt != nil {
					left := r.Cache.ExpiresAt.Sub(now)
					row.cacheLeft = &left
				}
				f.rows = append(f.rows, row)
			}
			continue
		}
		since := now
		m.notices.mu.Lock()
		if m.notices.downSince == nil {
			m.notices.downSince = map[string]time.Time{}
		}
		if p.LastSeen != nil {
			since = *p.LastSeen
		} else if t, ok := m.notices.downSince[p.Node]; ok {
			since = t
		}
		m.notices.downSince[p.Node] = since
		m.notices.mu.Unlock()
		f.down = append(f.down, downPeer{node: p.Node, since: since})
	}
	return f
}

// digestText is the status table. It holds names, states and times, and each session's last line
// as quoted data.
func digestText(f fleet, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "status at %s: %d sessions\n", now.UTC().Format(time.RFC3339), len(f.rows))
	b.WriteString("session | node | state | since | last line (agent text, quoted) | cache left\n")
	for _, r := range f.rows {
		left := "-"
		if r.cacheLeft != nil {
			left = "lapsed"
			if *r.cacheLeft > 0 {
				left = r.cacheLeft.Truncate(time.Second).String()
			}
		}
		fmt.Fprintf(&b, "%s | %s | %s | %s | %s | %s\n", r.name, r.node, r.state, r.since.UTC().Format(time.RFC3339),
			strconv.Quote(firstLine(r.lastLine, digestLineRunes)), left)
	}
	for _, d := range f.down {
		fmt.Fprintf(&b, "%s: unreachable since %s; its sessions are not known and are not idle\n", d.node, d.since.UTC().Format(time.RFC3339))
	}
	return b.String()
}

// digest is the table for the chief's wake-up, built now.
func (m *Manager) digest(ctx context.Context, now time.Time) string {
	return digestText(m.fleet(ctx, now), now)
}

type crashedSession struct {
	name, role string
	state      State
	since      time.Time
	lastLine   string
}

// noteCrashed remembers a session that Recover found live and marked dead (node_restart), as it was.
// The root chief and terminal sessions are left out: the root chief reads the notice, and a terminal is not a worker.
func (m *Manager) noteCrashed(rec *Record, was Status) {
	if isRootChief(rec.Meta()) || isTerminalSession(rec) {
		return
	}
	m.notices.mu.Lock()
	defer m.notices.mu.Unlock()
	m.notices.crashed = append(m.notices.crashed, crashedSession{
		name: rec.Name(), role: rec.Meta().Role, state: was.State, since: was.Since, lastLine: was.LastLine,
	})
}

func (m *Manager) catchupText(list []crashedSession) string {
	slices.SortFunc(list, func(a, b crashedSession) int { return strings.Compare(a.name, b.name) })
	var b strings.Builder
	fmt.Fprintf(&b, "the node restarted; %d sessions were live and were marked dead (node_restart). Op resumed none of them.\n", len(list))
	for _, c := range list {
		now := "state unknown"
		if rec, _, err := m.Lookup(c.name); err == nil {
			now = "now " + string(rec.Status().State)
		}
		fmt.Fprintf(&b, "local/%s was %s since %s, last line %s; %s\n", c.name, c.state, c.since.UTC().Format(time.RFC3339),
			strconv.Quote(firstLine(c.lastLine, digestLineRunes)), now)
	}
	return b.String()
}

// flushWake delivers the pending catch-up once the chief is idle with an empty inbox: a message
// from the owner is in the inbox first, and the chief's turn on it comes first.
func (m *Manager) flushWake() {
	m.notices.mu.Lock()
	crashed := m.notices.crashed
	m.notices.mu.Unlock()
	if len(crashed) == 0 {
		return
	}
	rec, run, err := m.lookupTarget(ChiefAlias)
	if err != nil || run == nil {
		return
	}
	if empty, err := rec.InboxEmpty(); rec.Status().State != Idle || err != nil || !empty {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), digestWithin)
	defer cancel()
	if _, _, err := m.noticeTarget(m.noticesTo(rec.Name()), NoticeCatchup, m.catchupText(crashed)+m.digest(ctx, time.Now())); err != nil {
		m.log(rec.Name(), "session.notice", "error", "cannot send the catchup notice to the chief", "", err)
		return
	}
	m.notices.mu.Lock()
	m.notices.crashed = nil
	m.notices.mu.Unlock()
}

// logWatchConfigOnce logs a bad watch.json when its message differs from the last one logged.
func (m *Manager) logWatchConfigOnce(what string, err error) {
	m.notices.mu.Lock()
	again := m.notices.cfgErr != err.Error()
	m.notices.cfgErr = err.Error()
	m.notices.mu.Unlock()
	if again {
		m.log("", "session.notice", "error", what+": "+err.Error(), "", err)
	}
}
