package node

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
)

const (
	resumeChiefFile = "resume-chief"
	resumePoll      = 250 * time.Millisecond
	// resumeWait outlasts the old node's window (UpgradeWindow) by the time it needs to write the record.
	resumeWait = UpgradeWindow + 15*time.Second
)

// HandoverResumer is an optional Service method: start the chief session again.
type HandoverResumer interface {
	ResumeAfterHandover(ctx context.Context) error
}

// resumeMarker is the file a node leaves for its successor for every upgrade or restart.
// It holds the upgrade id.
type resumeMarker struct {
	ID string `json:"id"`
}

func resumeMarkerPath(stateDir string) string {
	return filepath.Join(dirPath(stateDir), resumeChiefFile)
}

func writeResumeMarker(stateDir, id string) error {
	b, err := json.Marshal(resumeMarker{ID: id})
	if err != nil {
		return err
	}
	return atomicfile.Write(resumeMarkerPath(stateDir), append(b, '\n'), 0o600)
}

func removeResumeMarker(stateDir string) { _ = os.Remove(resumeMarkerPath(stateDir)) }

// resumeAfterHandover runs in every node. With no marker it returns at once. With one, it waits
// for upgrade.json to name the marker's id as upgraded: a rollback or a handover that never ends drops
// the marker and starts nothing. The marker is removed before the chief starts, so it fires once.
func resumeAfterHandover(ctx context.Context, opts Options) {
	var resumers []HandoverResumer
	for _, s := range opts.Services {
		if r, ok := s.(HandoverResumer); ok {
			resumers = append(resumers, r)
		}
	}
	b, err := os.ReadFile(resumeMarkerPath(opts.StateDir))
	if err != nil {
		return
	}
	var m resumeMarker
	if json.Unmarshal(b, &m) != nil || m.ID == "" || len(resumers) == 0 {
		removeResumeMarker(opts.StateDir)
		return
	}
	log := func(level, msg string, err error) { logNode(opts.Logger, "node.resume_handover", level, msg, err) }
	deadline := time.NewTimer(resumeWait)
	defer deadline.Stop()
	tick := time.NewTicker(resumePoll)
	defer tick.Stop()
	readFailed := false
	for {
		rec, err := ReadUpgrade(opts.StateDir)
		switch {
		case err == nil && rec.ID == m.ID && rec.Outcome == OutcomeUpgraded:
			removeResumeMarker(opts.StateDir)
			var errs []error
			for _, r := range resumers {
				errs = append(errs, r.ResumeAfterHandover(ctx))
			}
			if err := errors.Join(errs...); err != nil {
				log("error", "resume the chiefs after the handover", err)
			} else {
				log("info", "resumed the chiefs after the handover", nil)
			}
			return
		case err == nil && rec.ID == m.ID && rec.Outcome == OutcomeRolledBack:
			removeResumeMarker(opts.StateDir)
			return
		case err != nil && !errors.Is(err, fs.ErrNotExist) && !readFailed:
			readFailed = true
			log("error", "read the upgrade record before resuming the chiefs", err)
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			removeResumeMarker(opts.StateDir)
			return
		case <-ctx.Done():
			removeResumeMarker(opts.StateDir)
			return
		}
	}
}
