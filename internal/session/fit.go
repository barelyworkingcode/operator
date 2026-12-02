package session

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/protocol"
)

// Every answer of peek, watch and wait must fit in one protocol frame. JSON encoding grows a
// text (`<`, `>`, `&` six-fold, control characters too), so the caps count encoded bytes.
const (
	// FrameHeadroom is kept free in a frame for its envelope: id, type, method, trace.
	FrameHeadroom = 4 << 10
	// MaxLineBytes cuts one rendered line; a cut line ends in CutMarker.
	MaxLineBytes = 32 << 10
	// MaxReplyBytes cuts the reply of wait; a cut reply ends in CutMarker.
	MaxReplyBytes = 128 << 10
	// MaxLinesFrameBytes is the encoded size of the lines in one peek answer or watch event.
	MaxLinesFrameBytes = 768 << 10
	CutMarker          = " [cut]"
)

// cutText cuts s to at most max bytes, on a rune boundary, and ends it with CutMarker.
func cutText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	n := max - len(CutMarker)
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + CutMarker
}

func encodedLen(s string) int {
	b, _ := json.Marshal(s)
	return len(b) + 1 // the comma
}

// fitLines keeps the newest lines whose encoded size stays inside budget. Each line is cut first.
func fitLines(lines []string, budget int) []string {
	size, from := 0, len(lines)
	for from > 0 {
		n := encodedLen(cutText(lines[from-1], MaxLineBytes))
		if size+n > budget {
			break
		}
		size += n
		from--
	}
	out := make([]string, 0, len(lines)-from)
	for _, l := range lines[from:] {
		out = append(out, cutText(l, MaxLineBytes))
	}
	return out
}

// chunkLines splits lines into groups that each fit inside budget, oldest first. Nothing is dropped.
func chunkLines(lines []string, budget int) [][]string {
	var out [][]string
	var cur []string
	size := 0
	for _, l := range lines {
		l = cutText(l, MaxLineBytes)
		n := encodedLen(l)
		if len(cur) > 0 && size+n > budget {
			out = append(out, cur)
			cur, size = nil, 0
		}
		cur = append(cur, l)
		size += n
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// CheckMessage refuses a message whose encoded send request would not fit in one frame.
func CheckMessage(name, text string) error {
	return CheckSend(SendParams{Name: name, Text: text})
}

// CheckSend is CheckMessage for a request that may carry images.
func CheckSend(p SendParams) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if limit := protocol.MaxFrameBytes - FrameHeadroom; len(b) > limit {
		return fmt.Errorf("the message is %d bytes once encoded (<, > and & take 6 bytes each); the limit is %d", len(b), limit)
	}
	return nil
}
