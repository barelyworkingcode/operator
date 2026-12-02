package session

import "strings"

const (
	esc = 0x1b
	bel = 0x07
)

// screenLines is the plain text of a terminal's output: escape sequences gone, a run of CRs then LF one line end, a lone CR
// starting the line again, every other control dropped. A last line with no line end is kept.
func screenLines(b []byte) []string {
	var lines []string
	var cur []byte
	flush := func() {
		lines = append(lines, strings.Map(func(r rune) rune {
			if r >= 0x80 && r <= 0x9f {
				return -1
			}
			return r
		}, strings.ToValidUTF8(string(cur), "")))
		cur = cur[:0]
	}
	for i := 0; i < len(b); {
		c := b[i]
		switch {
		case c == esc:
			i = skipEscape(b, i)
			continue
		case c == '\n':
			flush()
		case c == '\r':
			j := i
			for j+1 < len(b) && b[j+1] == '\r' {
				j++
			}
			i = j
			if i+1 < len(b) && b[i+1] == '\n' {
				i++
				flush()
			} else {
				cur = cur[:0]
			}
		case c < 0x20 || c == 0x7f:
		default:
			cur = append(cur, c)
		}
		i++
	}
	if len(cur) > 0 {
		flush()
	}
	return lines
}

// skipEscape returns the index after the escape sequence that starts at b[i]; one that is cut off ends the input.
func skipEscape(b []byte, i int) int {
	i++
	if i >= len(b) {
		return i
	}
	kind := b[i]
	if kind == '\n' || kind == '\r' {
		return i // a line end after ESC is not part of the sequence
	}
	i++
	switch kind {
	case '[':
		for i < len(b) {
			c := b[i]
			i++
			if c >= 0x40 && c <= 0x7e {
				break
			}
		}
	case ']', 'P', 'X', '^', '_':
		for i < len(b) {
			if b[i] == bel && kind == ']' {
				return i + 1
			}
			if b[i] == esc && i+1 < len(b) && b[i+1] == '\\' {
				return i + 2
			}
			i++
		}
	default:
		// Intermediate bytes, then one final byte: ESC ( B, ESC 7, ESC =.
		for kind >= 0x20 && kind <= 0x2f && i < len(b) {
			kind = b[i]
			i++
		}
	}
	return i
}

// lastLine is the last line with text in it, or "".
func lastLine(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			return lines[i]
		}
	}
	return ""
}
