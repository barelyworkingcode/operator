package session

import "barelyworkingcode/operator/internal/topic"

// stampReplies gives each entry that answers input the topic of that input. Consecutive user entries form
// a burst; the entries after it, up to the next user entry, take topic.Common of the burst. An entry before
// any user entry has none.
func stampReplies(entries []TranscriptEntry) {
	var burst []string
	inBurst := false
	common := ""
	for i := range entries {
		e := &entries[i]
		switch e.Kind {
		case "user":
			if !inBurst {
				burst, inBurst = burst[:0], true
			}
			burst = append(burst, e.Topic)
		case "assistant", "tool", "result", "skill":
			if inBurst {
				common, inBurst = topic.Common(burst), false
			}
			e.Topic = common
		}
	}
}
