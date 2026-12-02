package main

import (
	"go/ast"
	"go/parser"
	"strings"
)

// engineAllowed are the paths that may name an engine: the container package tree and the default
// of a host row that has no runtime.
var engineAllowed = []string{"internal/container/", "internal/hosts/hosts.go"}

var engineConsts = map[string]bool{"Docker": true, "Apple": true, "CloudHV": true, "Krun": true}

var engineImports = []string{"apple", "cloudhv", "docker", "krun"}

// engineNames fails a production file that names an engine (container.Krun and the like) or imports an
// engine package, outside engineAllowed. It reads selectors and imports, not string literals.
func (l *linter) engineNames() {
	for _, rel := range goFiles(l.root, []string{"internal", "cmd"}, false) {
		if strings.HasSuffix(rel, "_test.go") || engineAllowedPath(rel) {
			continue
		}
		f, err := parser.ParseFile(l.fset, rel, nil, 0)
		if err != nil {
			l.fail(rel, 0, "does not parse: %v", err)
			continue
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			for _, e := range engineImports {
				if path == modPath+"internal/container/"+e {
					l.fail(rel, l.fset.Position(imp.Pos()).Line, "imports the %s engine: ask the container.Runtime contract", e)
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "container" && engineConsts[sel.Sel.Name] {
				l.fail(rel, l.fset.Position(sel.Pos()).Line, "names the engine container.%s: ask a level of isolation or a Capabilities field instead", sel.Sel.Name)
			}
			return true
		})
	}
}

func engineAllowedPath(rel string) bool {
	for _, a := range engineAllowed {
		if rel == a || strings.HasSuffix(a, "/") && strings.HasPrefix(rel, a) {
			return true
		}
	}
	return false
}
