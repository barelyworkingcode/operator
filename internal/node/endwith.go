package node

import (
	"sync"
	"time"
)

// DefaultEndLaunchWindow is how long a node that ends with its session waits for a first session.
const DefaultEndLaunchWindow = 2 * time.Minute

// SessionWatcher is an optional Service method set: the node ends with its sessions when a service
// can say when none is live. The session manager is one.
type SessionWatcher interface {
	LiveSessions() int
	OnNoLiveSessions(fn func())
}

// watchEnd makes the node end as node.down does once a session has run and none has been live for
// EndWithSession, or once EndLaunchWindow passes with no session live. It waits on the manager's
// change notification and two timers; nothing polls. It does nothing when EndWithSession is 0.
func (r *nodeRun) watchEnd() {
	grace := r.opts.EndWithSession
	if grace <= 0 {
		return
	}
	var w SessionWatcher
	for _, s := range r.opts.Services {
		if sw, ok := s.(SessionWatcher); ok {
			w = sw
			break
		}
	}
	if w == nil {
		return
	}
	window := r.opts.EndLaunchWindow
	if window <= 0 {
		window = DefaultEndLaunchWindow
	}
	end := func() { r.downOnce.Do(func() { close(r.downRequested) }) }

	var mu sync.Mutex
	var gen int
	var timer *time.Timer
	// arm ends the node after d when no session is live then and no later fall to zero re-armed it.
	arm := func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		gen++
		mine := gen
		if timer != nil {
			timer.Stop()
		}
		timer = time.AfterFunc(d, func() {
			mu.Lock()
			current := mine == gen
			mu.Unlock()
			if current && w.LiveSessions() == 0 {
				end()
			}
		})
	}
	w.OnNoLiveSessions(func() { arm(grace) })
	arm(window)
	go func() {
		<-r.serveCtx.Done()
		mu.Lock()
		gen++
		if timer != nil {
			timer.Stop()
		}
		mu.Unlock()
	}()
}
