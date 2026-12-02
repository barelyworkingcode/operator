package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var bannedWords = regexp.MustCompile(`(?i)playwright|webkit|chromium|launch|viewport`)

// viewNumbers are the view sizes: they live in e2e/page/views.go and nowhere else.
var viewNumbers = map[string]bool{"466": true, "678": true, "1280": true, "800": true}

// page checks the page tests (e2e/page/<pkg>/ and e2e/page/serial/<pkg>/) and the page library's one settings file.
func (l *linter) page() {
	testFns := 0
	for _, rel := range goFiles(l.root, []string{"e2e/page"}, false) {
		if rel == "e2e/page/views.go" {
			continue
		}
		l.viewNumbers(rel)
	}
	for _, rel := range goFiles(l.root, []string{"e2e/page"}, true) {
		if strings.Count(rel, "/") < 3 {
			continue
		}
		testFns += l.pageFile(rel)
	}
	cli := 0
	for _, rel := range goFiles(l.root, testDirs, true) {
		cli += countTests(l.fset, l.root, rel)
	}
	if testFns > 0 && testFns >= cli {
		l.fail("e2e/page", 0, "%d page tests against %d CLI tests: the page suite must stay smaller than the CLI suite", testFns, cli)
	}
}

func countTests(fset *token.FileSet, root, rel string) int {
	f, err := parser.ParseFile(fset, rel, mustRead(filepath.Join(root, rel)), 0)
	if err != nil {
		return 0
	}
	n := 0
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && strings.HasPrefix(fd.Name.Name, "Test") && len(fd.Name.Name) > 4 {
			n++
		}
	}
	return n
}

func mustRead(p string) []byte { b, _ := os.ReadFile(p); return b }

func (l *linter) viewNumbers(rel string) {
	f, err := parser.ParseFile(l.fset, rel, mustRead(filepath.Join(l.root, rel)), 0)
	if err != nil {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if b, ok := n.(*ast.BasicLit); ok && b.Kind == token.INT && viewNumbers[b.Value] {
			l.fail(rel, l.fset.Position(b.Pos()).Line, "%s is a view size: set it in e2e/page/views.go only", b.Value)
		}
		return true
	})
}

// pageFile checks one test file of a page package and returns its number of Test functions.
func (l *linter) pageFile(rel string) int {
	src := mustRead(filepath.Join(l.root, rel))
	f, err := parser.ParseFile(l.fset, rel, src, parser.ParseComments)
	if err != nil {
		l.fail(rel, 0, "does not parse: %v", err)
		return 0
	}
	n := 0
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && strings.HasPrefix(fd.Name.Name, "Test") && len(fd.Name.Name) > 4 && fd.Name.Name != "TestMain" {
			n++
		}
	}
	// A file with no test function (main_test.go with TestMain) carries no headers.
	if n > 0 {
		var feature, cli bool
		for i, ln := range strings.Split(string(src), "\n") {
			m := pageHdr.FindStringSubmatch(strings.TrimSpace(ln))
			if m == nil {
				continue
			}
			switch m[1] {
			case "owns":
				l.fail(rel, i+1, "page tests are not selected by owner: drop the `// owns:` header")
			case "feature":
				feature = feature || strings.TrimSpace(m[2]) != ""
			case "cli":
				cli = true
				for _, v := range strings.Split(m[2], ",") {
					if v = strings.TrimSpace(v); v == "" || l.verbs[key(v)] == "" {
						l.fail(rel, i+1, "cli verb %q is not in e2e/lint/verbs.txt: use the verb as typed, e.g. `topic new`", v)
					}
				}
			}
		}
		if !feature {
			l.fail(rel, 1, "needs a `// feature: <ids>` header")
		}
		if !cli {
			l.fail(rel, 1, "needs a `// cli: <verbs>` header")
		}
	}
	l.banned(rel, f)
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == "os/exec" {
			l.fail(rel, l.fset.Position(im.Pos()).Line, "imports os/exec: a page test drives the browser through e2e/page and op through fx")
		}
	}
	ast.Inspect(f, func(x ast.Node) bool {
		switch v := x.(type) {
		case *ast.BasicLit:
			if v.Kind == token.STRING && bannedWords.MatchString(v.Value) {
				l.fail(rel, l.fset.Position(v.Pos()).Line, "string %s names the browser or a viewport: the browser and the views belong to e2e/page", v.Value)
			}
			if v.Kind == token.INT && viewNumbers[v.Value] {
				l.fail(rel, l.fset.Position(v.Pos()).Line, "%s is a view size: set it in e2e/page/views.go only", v.Value)
			}
		case *ast.Ident:
			if v.Name == "Chromium" && !strings.HasPrefix(rel, "e2e/page/serial/passkey/") {
				l.fail(rel, l.fset.Position(v.Pos()).Line, "Chromium: only e2e/page/serial/passkey may launch Chromium")
			}
			if v.Name == "NewContext" {
				l.fail(rel, l.fset.Position(v.Pos()).Line, "NewContext: a context comes from View.Open")
			}
		}
		return true
	})
	return n
}
