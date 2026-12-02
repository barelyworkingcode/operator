package node

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/fleet"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/session"
)

type consoleStatus struct {
	out       io.Writer
	stateDir  string
	sessions  *session.Manager
	upgrade   *node.SelfUpgrade
	startedAt time.Time

	mu                  sync.Mutex
	checking, synced    bool
	syncState, lastBody string
	lostSince           time.Time
}

func (c *consoleStatus) Register(*serve.Server)      { c.emit(false) }
func (c *consoleStatus) Close(context.Context) error { return nil }

func (c *consoleStatus) Watch(ctx context.Context) {
	poll, hb := time.NewTicker(5*time.Second), time.NewTicker(10*time.Minute)
	defer poll.Stop()
	defer hb.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
			c.emit(false)
		case <-hb.C:
			c.emit(true)
		}
	}
}

func (c *consoleStatus) SetChecking(v bool) {
	c.mu.Lock()
	c.checking = v
	c.emitLocked(false)
	c.mu.Unlock()
}

func (c *consoleStatus) SyncDone(err error) {
	c.mu.Lock()
	c.checking = false
	c.syncState = "ok"
	if err != nil {
		c.syncState = "error"
	}
	c.emitLocked(false)
	c.mu.Unlock()
}

func (c *consoleStatus) emit(force bool) {
	c.mu.Lock()
	c.emitLocked(force)
	c.mu.Unlock()
}

func (c *consoleStatus) emitLocked(force bool) {
	now := time.Now().UTC()
	cs, chief := chiefpin.CurrentStatus(), "standalone"
	c.synced = c.synced || cs.State == fleet.StateSynced
	switch {
	case cs.State == "":
		c.lostSince = time.Time{}
	case cs.State == fleet.StateSynced && cs.Error == "":
		c.lostSince, chief = time.Time{}, "following chief"
	default:
		if c.lostSince.IsZero() {
			c.lostSince = now
		}
		chief = "not following chief since " + c.lostSince.Format(time.RFC3339)
	}
	st, dl := c.upgrade.Status(), c.upgrade.Downloading()
	latest, up := "none", "idle"
	if dl != "" {
		latest = dl
	} else if st != nil && st.Version != "" {
		latest = st.Version
	} else if c.synced {
		latest = buildinfo.Version
	}
	switch {
	case st != nil && st.State == node.UpgradeSwapping:
		up = "swapping"
	case dl != "":
		up = "downloading " + dl
	case st != nil && st.State == node.UpgradeWaiting:
		up = "waiting for sessions to finish"
	case c.checking:
		up = "checking"
	default:
		if rec, err := node.ReadUpgrade(c.stateDir); err == nil && rec.Outcome == node.OutcomeRolledBack && rec.At.After(c.startedAt) {
			up = "rolled back"
		}
	}
	body := fmt.Sprintf("build %s running; latest known %s; %s; upgrade: %s; sessions: %d; sync: %s",
		buildinfo.Version, latest, chief, up, c.sessions.LiveSessions(), c.syncState)
	if !force && body == c.lastBody {
		return
	}
	c.lastBody = body
	fmt.Fprintf(c.out, "%s %s\n", now.Format(time.RFC3339), body)
}
