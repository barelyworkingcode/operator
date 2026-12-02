package topic

import "sync"

// Turn collects the topic of each input that reached a chief during one turn. It is the one rule for which
// topic a chief turn belongs to.
type Turn struct {
	mu  sync.Mutex
	ids []string
}

// Note records an input that reached the chief. id "" is an input with no topic.
func (t *Turn) Note(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ids = append(t.ids, id)
}

// Topic is the one id every input shares, or "" when none arrived, they differ, or one had none.
func (t *Turn) Topic() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return Common(t.ids)
}

// Reset clears the inputs at the end of a turn.
func (t *Turn) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ids = nil
}

// Common is the one non-empty id all of ids share, else "".
func Common(ids []string) string {
	if len(ids) == 0 || ids[0] == "" {
		return ""
	}
	for _, id := range ids[1:] {
		if id != ids[0] {
			return ""
		}
	}
	return ids[0]
}
