package stats

import (
	"fmt"
	"io"
	"time"

	"barelyworkingcode/operator/internal/session"
)

// coldLine says when the next turn of a cold-restart chief starts fresh; the first rule that holds wins.
func coldLine(c session.ColdBrief, used int, now time.Time) string {
	switch {
	case c.DueAt != nil && c.DueAt.After(now):
		return fmt.Sprintf("cold restart in %s (estimate): the next turn after that starts fresh from the transcript and op goal ls", cacheSpan(c.DueAt.Sub(now)))
	case c.DueAt != nil:
		return "cold restart due now: the chief is cleared when it next rests"
	case c.SkippedBelow > 0:
		return fmt.Sprintf("cold restart skipped: context %d tokens is below %d; the next turn re-reads it", used, c.SkippedBelow)
	case c.ClearedAt != nil:
		return fmt.Sprintf("cold restart %s ago: the next turn starts fresh from the transcript and op goal ls", cacheSpan(now.Sub(*c.ClearedAt)))
	}
	return "cold restart unknown (no cache tier yet)"
}

func writeColdLine(w io.Writer, res session.StatsResult, now time.Time) {
	if res.ColdRestart != nil {
		used := 0
		if res.Context != nil {
			used = res.Context.Used
		}
		fmt.Fprintln(w, coldLine(*res.ColdRestart, used, now))
	}
}
