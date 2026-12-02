// Command lint enforces the test rules of docs/testing.md: headers, test counts, evidence,
// black-box imports, owns paths and verb coverage.
package main

import (
	_ "embed"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

//go:embed verbs.txt
var verbsTxt string

const modPath = "barelyworkingcode/operator/"

var (
	hdrRe    = regexp.MustCompile(`^//\s*(verb|owns):\s*(.*)$`)
	pageHdr  = regexp.MustCompile(`^//\s*(feature|cli|owns):\s*(.*)$`)
	nonAlnum = regexp.MustCompile(`[^a-z0-9]`)
	blackBox = []string{"e2e/verbs", "e2e/journeys", "e2e/channel", "e2e/wire", "e2e/fx", "e2e/page"}
	testDirs = []string{"e2e/verbs", "e2e/journeys", "e2e/channel", "e2e/wire"}
)

type linter struct {
	root  string
	bad   int
	fset  *token.FileSet
	verbs map[string]string // key (alnum, lower) -> verb as typed
	// seen and seenIn hold, for each verb key, the test names of all its files and the first file: the OK test may sit in any of them.
	seen   map[string]map[string]bool
	seenIn map[string]string
}

func (l *linter) fail(file string, line int, format string, a ...any) {
	l.bad++
	if line > 0 {
		fmt.Printf("%s:%d: %s\n", file, line, fmt.Sprintf(format, a...))
		return
	}
	fmt.Printf("%s: %s\n", file, fmt.Sprintf(format, a...))
}

func key(s string) string { return nonAlnum.ReplaceAllString(strings.ToLower(s), "") }

func goFiles(root string, dirs []string, tests bool) []string {
	var out []string
	for _, d := range dirs {
		filepath.WalkDir(filepath.Join(root, d), func(p string, de fs.DirEntry, err error) error {
			if err != nil || de.IsDir() || !strings.HasSuffix(p, ".go") {
				return nil
			}
			if tests && !strings.HasSuffix(p, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
			return nil
		})
	}
	sort.Strings(out)
	return out
}

func main() { os.Exit(run()) }

func run() int {
	flag.Parse()
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, "lint: not in a git tree")
		return 2
	}
	l := &linter{root: strings.TrimSpace(string(out)), fset: token.NewFileSet(), verbs: map[string]string{}, seen: map[string]map[string]bool{}, seenIn: map[string]string{}}
	for _, v := range strings.Split(verbsTxt, "\n") {
		if v = strings.TrimSpace(v); v != "" {
			l.verbs[key(v)] = v
		}
	}
	have := map[string]bool{}
	for _, f := range goFiles(l.root, testDirs, true) {
		l.testFile(f, have)
	}
	for _, f := range goFiles(l.root, blackBox, false) {
		l.imports(f)
	}
	l.pairs()
	l.page()
	l.engineNames()
	l.helpCites()
	l.hintVerbs()
	l.cliExamples()
	l.coverage(have)
	l.journeys()
	if l.bad > 0 {
		fmt.Printf("lint: %d problem(s)\n", l.bad)
		return 1
	}
	fmt.Println("lint: ok")
	return 0
}

func (l *linter) testFile(rel string, have map[string]bool) {
	src, err := os.ReadFile(filepath.Join(l.root, rel))
	if err != nil {
		l.fail(rel, 0, "%v", err)
		return
	}
	f, err := parser.ParseFile(l.fset, rel, src, parser.ParseComments)
	if err != nil {
		l.fail(rel, 0, "does not parse: %v", err)
		return
	}
	var verbs []string
	var owns []string
	var verbLine, ownsLine int
	nOwns := 0
	for i, ln := range strings.Split(string(src), "\n") {
		m := hdrRe.FindStringSubmatch(strings.TrimSpace(ln))
		if m == nil {
			continue
		}
		if m[1] == "verb" {
			verbs = append(verbs, strings.TrimSpace(m[2]))
			verbLine = i + 1
			continue
		}
		nOwns++
		ownsLine = i + 1
		for _, o := range strings.Split(m[2], ",") {
			if o = strings.TrimSpace(o); o != "" {
				owns = append(owns, o)
			}
		}
	}
	inVerbs := strings.HasPrefix(rel, "e2e/verbs/") || strings.HasPrefix(rel, "e2e/wire/")
	if inVerbs {
		switch {
		case len(verbs) != 1:
			l.fail(rel, 1, "needs exactly one `// verb: <verb>` header, found %d: add or remove lines", len(verbs))
		case l.verbs[key(verbs[0])] == "":
			l.fail(rel, verbLine, "verb %q is not one of the %d in e2e/lint/verbs.txt: use the verb as typed, e.g. `topic new`", verbs[0], len(l.verbs))
		}
		if nOwns != 1 {
			l.fail(rel, 1, "needs exactly one `// owns:` header, found %d: add or merge lines", nOwns)
		}
	}
	for _, o := range owns {
		if _, err := os.Stat(filepath.Join(l.root, o)); err != nil {
			l.fail(rel, ownsLine, "owns path %q does not exist: fix the path or drop it", o)
		}
	}
	if inVerbs && len(verbs) == 1 && l.verbs[key(verbs[0])] != "" {
		have[l.verbs[key(verbs[0])]] = true
		l.count(rel, f, key(verbs[0]))
	}
	l.banned(rel, f)
}

// count: extra tests need evidence; it records the test names so pairs can check the OK test across the verb's files.
func (l *linter) count(rel string, f *ast.File, vk string) {
	seen := l.seen[vk]
	if seen == nil {
		seen = map[string]bool{}
		l.seen[vk] = seen
		l.seenIn[vk] = rel
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Recv != nil || !strings.HasPrefix(fd.Name.Name, "Test") || len(fd.Name.Name) == 4 {
			continue
		}
		n := fd.Name.Name
		seen[n] = true
		if key(n) == "test"+vk+"ok" {
			continue
		}
		ev := false
		if fd.Doc != nil {
			for _, c := range fd.Doc.List {
				if strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(c.Text, "//")), "evidence:") {
					ev = true
				}
			}
		}
		if !ev {
			l.fail(rel, l.fset.Position(fd.Pos()).Line, "%s is not Test<Verb>OK and has no `// evidence:` line in its doc comment: add real usage or a bug, or delete it", n)
		}
	}
}

// pairs: every verb has a Test<Verb>OK in one of its files.
func (l *linter) pairs() {
	vks := make([]string, 0, len(l.seen))
	for vk := range l.seen {
		vks = append(vks, vk)
	}
	sort.Strings(vks)
	for _, vk := range vks {
		found := false
		for n := range l.seen[vk] {
			if key(n) == "test"+vk+"ok" {
				found = true
			}
		}
		if !found {
			l.fail(l.seenIn[vk], 1, "missing Test<Verb>OK for verb key %q: add it", vk)
		}
	}
}

func (l *linter) banned(rel string, f *ast.File) {
	timeName := "time"
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == "time" && im.Name != nil {
			timeName = im.Name.Name
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		se, ok := n.(*ast.SelectorExpr)
		if ok {
			if x, ok := se.X.(*ast.Ident); ok {
				line := l.fset.Position(se.Pos()).Line
				switch {
				case x.Name == "testing" && se.Sel.Name == "Short":
					l.fail(rel, line, "testing.Short is banned: tests always run in full")
				case se.Sel.Name == "Skip" || se.Sel.Name == "SkipNow" || se.Sel.Name == "Skipf":
					l.fail(rel, line, "%s.%s is banned: a missing dependency is a failure, use t.Fatal", x.Name, se.Sel.Name)
				}
			}
		}
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if se, ok := c.Fun.(*ast.SelectorExpr); ok {
			if x, ok := se.X.(*ast.Ident); ok && x.Name == timeName && se.Sel.Name == "Sleep" && len(c.Args) == 1 {
				if ms, ok := millis(c.Args[0], timeName); !ok || ms > 100 {
					l.fail(rel, l.fset.Position(c.Pos()).Line, "time.Sleep over 100ms (or not a literal): use fx.Eventually")
				}
			}
		}
		return true
	})
}

var unitMs = map[string]float64{"Nanosecond": 1e-6, "Microsecond": 1e-3, "Millisecond": 1, "Second": 1000, "Minute": 60000, "Hour": 3.6e6}

// millis evaluates `N * time.Unit`, `time.Unit` and `time.Duration(N) * time.Unit`.
func millis(e ast.Expr, tn string) (float64, bool) {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return millis(x.X, tn)
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && id.Name == tn {
			u, ok := unitMs[x.Sel.Name]
			return u, ok
		}
	case *ast.BasicLit:
		v, err := strconv.ParseFloat(x.Value, 64)
		return v, err == nil
	case *ast.CallExpr:
		if len(x.Args) == 1 {
			if s, ok := x.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Duration" {
				return millis(x.Args[0], tn)
			}
		}
	case *ast.BinaryExpr:
		a, ok1 := millis(x.X, tn)
		b, ok2 := millis(x.Y, tn)
		if !ok1 || !ok2 {
			return 0, false
		}
		// a bare number times a unit: the number carries no unit, so only the unit side scales.
		_, aLit := x.X.(*ast.BasicLit)
		_, bLit := x.Y.(*ast.BasicLit)
		switch {
		case x.Op == token.MUL && aLit && !bLit:
			return a * b, true
		case x.Op == token.MUL && bLit && !aLit:
			return a * b, true
		case x.Op == token.MUL:
			return a * b, true
		case x.Op == token.ADD:
			return a + b, true
		}
	}
	return 0, false
}

func (l *linter) imports(rel string) {
	f, err := parser.ParseFile(l.fset, rel, nil, parser.ImportsOnly)
	if err != nil {
		return
	}
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		if strings.HasPrefix(p, modPath+"internal/") {
			l.fail(rel, l.fset.Position(im.Pos()).Line, "imports %s: tests are black-box, drive op through the fixture instead", p)
		}
	}
}

func (l *linter) coverage(have map[string]bool) {
	var missing []string
	for _, v := range l.verbs {
		if !have[v] {
			missing = append(missing, v)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		l.bad++
		fmt.Printf("coverage: %d of %d verbs have no test file: %s\n", len(missing), len(l.verbs), strings.Join(missing, ", "))
	}
}

var journeyRe = regexp.MustCompile(`(?m)^func (TestJourney\w+)\(`)
var journeyDocRe = regexp.MustCompile("`(TestJourney\\w+)`")

// journeys: every TestJourney function has an entry in docs/journeys.md, and every entry a function.
func (l *linter) journeys() {
	doc, err := os.ReadFile(filepath.Join(l.root, "docs/journeys.md"))
	if err != nil {
		l.fail("docs/journeys.md", 0, "%v", err)
		return
	}
	inDoc := map[string]bool{}
	for _, m := range journeyDocRe.FindAllStringSubmatch(string(doc), -1) {
		inDoc[m[1]] = true
	}
	inCode := map[string]string{}
	for _, f := range goFiles(l.root, []string{"e2e/journeys"}, true) {
		src, err := os.ReadFile(filepath.Join(l.root, f))
		if err != nil {
			continue
		}
		for _, m := range journeyRe.FindAllStringSubmatch(string(src), -1) {
			inCode[m[1]] = f
		}
	}
	for name, f := range inCode {
		if !inDoc[name] {
			l.fail(f, 0, "%s has no entry in docs/journeys.md: add a section naming it in backticks", name)
		}
	}
	for name := range inDoc {
		if _, ok := inCode[name]; !ok {
			l.fail("docs/journeys.md", 0, "names %s, which is not a TestJourney function in e2e/journeys", name)
		}
	}
}
