package main

import (
	"go/ast"
	"go/parser"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	opHintRe   = regexp.MustCompile("(?:^|: |`|\")op ([^\n]*)")
	hintWordRe = regexp.MustCompile(`^[a-z][a-z-]*`)
	stockRe    = regexp.MustCompile(`^(CLAUDE|AGENTS)\.v(\d+)\.md$`)
)

// hintVerbs checks that every "op <verb>" in the binary's text names a line of verbs.txt. Earlier stock chief files are frozen and not scanned.
func (l *linter) hintVerbs() {
	verbs := map[string]bool{}
	for _, v := range strings.Split(verbsTxt, "\n") {
		if v = strings.TrimSpace(v); v != "" {
			verbs[v] = true
		}
	}
	for _, f := range goFiles(l.root, []string{"internal", "cmd"}, false) {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(l.fset, filepath.Join(l.root, f), nil, 0)
		if err != nil {
			l.fail(f, 0, "does not parse: %v", err)
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if kv, ok := n.(*ast.KeyValueExpr); ok && l.isRetiredMap(f, kv) {
				ast.Inspect(kv.Value, func(m ast.Node) bool { return l.hintLit(f, m, verbs) })
				return false
			}
			return l.hintLit(f, n, verbs)
		})
	}
	var texts []string
	js, _ := filepath.Glob(filepath.Join(l.root, staticDir, "*.js"))
	for _, p := range js {
		texts = append(texts, p)
	}
	texts = append(texts, filepath.Join(l.root, "internal/session/chief.md"))
	for _, p := range newestStock(l.root) {
		texts = append(texts, p)
	}
	sort.Strings(texts)
	for _, p := range texts {
		src, err := os.ReadFile(p)
		rel, _ := filepath.Rel(l.root, p)
		if err != nil {
			l.fail(filepath.ToSlash(rel), 0, "%v", err)
			continue
		}
		l.hintText(filepath.ToSlash(rel), 1, string(src), verbs)
	}
}

// isRetiredMap reports whether kv is a key of the retired map: only its value is a hint.
func (l *linter) isRetiredMap(file string, kv *ast.KeyValueExpr) bool {
	if file != "internal/cli/dispatch.go" {
		return false
	}
	lit, ok := kv.Key.(*ast.BasicLit)
	return ok && lit.Kind.String() == "STRING"
}

func (l *linter) hintLit(file string, n ast.Node, verbs map[string]bool) bool {
	lit, ok := n.(*ast.BasicLit)
	if !ok || lit.Kind.String() != "STRING" {
		return true
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		return true
	}
	l.hintText(file, l.fset.Position(lit.Pos()).Line, s, verbs)
	return true
}

// newestStock returns the CLAUDE and AGENTS stock files with the highest version.
func newestStock(root string) []string {
	best := map[string]int{}
	names, _ := os.ReadDir(filepath.Join(root, "internal/chiefdir/stock"))
	for _, e := range names {
		if m := stockRe.FindStringSubmatch(e.Name()); m != nil {
			if v, _ := strconv.Atoi(m[2]); v >= best[m[1]] {
				best[m[1]] = v
			}
		}
	}
	var out []string
	for k, v := range best {
		out = append(out, filepath.Join(root, "internal/chiefdir/stock", k+".v"+strconv.Itoa(v)+".md"))
	}
	return out
}

func (l *linter) hintText(file string, first int, text string, verbs map[string]bool) {
	for i, ln := range strings.Split(text, "\n") {
		ln = strings.TrimLeft(ln, " \t")
		for pos := 0; pos < len(ln); {
			loc := opHintRe.FindStringSubmatchIndex(ln[pos:])
			if loc == nil {
				break
			}
			tail := ln[pos+loc[2] : pos+loc[3]]
			words := hintWords(tail)
			pos += loc[3]
			// A noun followed by "<a|b>" is the usage line of its group.
			rest := tail[len(strings.Join(words, " ")):]
			// A literal that ends in "op <noun> " continues in code with the sub-verb.
			usage := strings.HasPrefix(rest, " <") || rest == " "
			if len(words) > 0 && !usage && !hintResolves(words, verbs) {
				l.fail(file, first+i, "hint names %q, which is not in e2e/lint/verbs.txt", "op "+strings.Join(words, " "))
			}
		}
	}
}

func hintWords(tail string) []string {
	var words []string
	for _, tok := range strings.Split(tail, " ") {
		w := hintWordRe.FindString(tok)
		if w == "" {
			break
		}
		words = append(words, w)
		if w != tok {
			break
		}
	}
	return words
}

func hintResolves(words []string, verbs map[string]bool) bool {
	min := 1
	if !verbs[words[0]] {
		min = 2
	}
	for n := len(words); n >= min; n-- {
		if verbs[strings.Join(words[:n], " ")] {
			return true
		}
	}
	return false
}
