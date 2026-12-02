package adapter

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// The node treats everything here as the agent's untrusted words: a path found in output only
// decides whether the session looks at a file (docs/PROTOCOL.md, "Assets").
const (
	MaxAssetPath       = 512
	maxTextCandidates  = 8
	maxAssetsPerLine   = 32
	maxMarkdownScan    = 1024    // bytes searched for a closing bracket or parenthesis
	maxMarkdownWork    = 1 << 20 // bytes searched in all, for one text block
	assetOriginBlock   = "block"
	assetOriginWrite   = "write"
	assetOriginMarkdow = "markdown"
)

var (
	writeExts = map[string]bool{"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true, "svg": true, "pdf": true}
	linkExts  = map[string]bool{"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true, "svg": true, "pdf": true,
		"zip": true, "csv": true, "xlsx": true, "docx": true, "pptx": true}

	lineTail   = regexp.MustCompile(`(?::[0-9]+(?::[0-9]+)?|#L[0-9]+(?:-L?[0-9]+)?)$`)
	schemeForm = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.\-]*:`)
	driveForm  = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
)

// fileName is the last element of a path, uncleaned.
func fileName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

func extOf(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return ""
	}
	return strings.ToLower(name[i+1:])
}

func hasScheme(s string) bool {
	return schemeForm.MatchString(s) && !driveForm.MatchString(s)
}

// candidatePath turns a path or markdown destination into the text the session resolves. ok is false for
// a destination with a scheme, a damaged escape, a control character, no text or more than MaxAssetPath bytes.
func candidatePath(dest string) (string, bool) {
	s := strings.TrimSpace(dest)
	s = lineTail.ReplaceAllString(s, "")
	if hasScheme(s) {
		return "", false
	}
	if strings.Contains(s, "%") {
		d, err := url.PathUnescape(s)
		if err != nil {
			return "", false
		}
		s = d
		if hasScheme(s) {
			return "", false
		}
	}
	if s == "" || len(s) > MaxAssetPath {
		return "", false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return s, true
}

func fileAsset(origin, path string) Asset {
	return Asset{Origin: origin, Name: fileName(path), Path: path}
}

// writeAsset is the asset of a file-write call, when its extension is one the node looks at.
func writeAsset(path string) (Asset, bool) {
	p, ok := candidatePath(path)
	if !ok || !writeExts[extOf(fileName(p))] {
		return Asset{}, false
	}
	return fileAsset(assetOriginWrite, p), true
}

// markdownAssets finds the local destinations of ![alt](dest) and [text](dest) in an agent's text.
func markdownAssets(text string) []Asset {
	var out []Asset
	work := maxMarkdownWork
	for i := 0; i < len(text) && len(out) < maxTextCandidates && work > 0; i++ {
		if text[i] != '[' {
			continue
		}
		closeAt := matching(text, i, '[', ']', &work)
		if closeAt < 0 || closeAt+1 >= len(text) || text[closeAt+1] != '(' {
			continue
		}
		openAt := closeAt + 1
		end := matching(text, openAt, '(', ')', &work)
		if end < 0 {
			continue
		}
		image := i > 0 && text[i-1] == '!'
		p, ok := candidatePath(destOf(text[openAt+1 : end]))
		if !ok {
			continue
		}
		if !image && !linkExts[extOf(fileName(p))] {
			continue
		}
		out = append(out, fileAsset(assetOriginMarkdow, p))
	}
	return out
}

// matching is the index of the bracket that closes the one at open, or -1. A backslash escapes the next byte.
// Every byte it reads is taken from work, so a text of open brackets costs linear time; at zero it gives up.
func matching(s string, open int, lb, rb byte, work *int) int {
	depth := 0
	for j := open; j < len(s) && j-open < maxMarkdownScan && *work > 0; j++ {
		*work--
		switch s[j] {
		case '\\':
			j++
		case lb:
			depth++
		case rb:
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return -1
}

// destOf is the destination of a link body: <angle form>, or the text up to the first space (a title follows).
func destOf(body string) string {
	body = strings.TrimSpace(body)
	if strings.HasPrefix(body, "<") {
		if end := strings.IndexByte(body, '>'); end > 0 {
			return body[1:end]
		}
	}
	if i := strings.IndexAny(body, " \t\n"); i >= 0 {
		return body[:i]
	}
	return body
}

// limitAssets drops a repeated path and everything past maxAssetsPerLine, in entry order, and removes an
// asset entry left with nothing. A path counts once for the whole line.
func limitAssets(entries []Entry) []Entry {
	seen := map[string]bool{}
	total := 0
	out := entries[:0]
	for _, e := range entries {
		kept := e.Assets[:0:0]
		for _, a := range e.Assets {
			if total == maxAssetsPerLine {
				break
			}
			if a.Path != "" {
				if seen[a.Path] {
					continue
				}
				seen[a.Path] = true
			}
			kept = append(kept, a)
			total++
		}
		e.Assets = kept
		if e.Kind == "asset" && len(kept) == 0 {
			continue
		}
		out = append(out, e)
	}
	return out
}

// assetsOf is the assets of entries, in order.
func assetsOf(entries []Entry) []Asset {
	var out []Asset
	for _, e := range entries {
		out = append(out, e.Assets...)
	}
	return out
}
