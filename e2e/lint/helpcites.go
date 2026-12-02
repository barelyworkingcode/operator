package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var citeRe = regexp.MustCompile(`cite:\s*"((?:[^"\\]|\\.)*)"`)

const staticDir = "internal/page/static"

// helpCites checks every cite:"<file>|<token>" of help-data.js: the file is under internal/page/static (or is docs/FEATURES.md) and holds
// the token. The token is a JS string literal, so its escapes are read as JS reads them.
func (l *linter) helpCites() {
	const data = staticDir + "/help-data.js"
	src, err := os.ReadFile(filepath.Join(l.root, data))
	if err != nil {
		l.fail(data, 0, "%v", err)
		return
	}
	for i, ln := range strings.Split(string(src), "\n") {
		for _, m := range citeRe.FindAllStringSubmatch(ln, -1) {
			file, tok, ok := strings.Cut(unescapeJS(m[1]), "|")
			if !ok || file == "" || tok == "" {
				l.fail(data, i+1, "cite %q is not <file>|<token>", m[1])
				continue
			}
			path := filepath.Join(l.root, staticDir, file)
			if file == "docs/FEATURES.md" {
				path = filepath.Join(l.root, file)
			} else if strings.Contains(file, "/") {
				l.fail(data, i+1, "cite file %q is not a file of %s", file, staticDir)
				continue
			}
			body, err := os.ReadFile(path)
			if err != nil {
				l.fail(data, i+1, "cite file %s does not exist", file)
			} else if !strings.Contains(string(body), tok) {
				l.fail(data, i+1, "%s no longer holds the cited token %q", file, tok)
			}
		}
	}
}

func unescapeJS(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
