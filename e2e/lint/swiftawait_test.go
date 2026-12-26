package main

import (
	"go/token"
	"os"
	"path/filepath"
	"testing"
)

func TestSwiftAwait(t *testing.T) {
	cases := []struct {
		name string
		src  string
		bad  int
	}{
		{"await in assertion", "let v = try XCTUnwrap(await f())\n", 1},
		{"awaited first", "let v = await f()\nXCTAssertEqual(v, 1)\n", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "apps/native/Tests/OperatorCoreTests")
			os.MkdirAll(dir, 0o755)
			os.WriteFile(filepath.Join(dir, "X.swift"), []byte(c.src), 0o644)
			l := &linter{root: root, fset: token.NewFileSet()}
			l.swiftAwait()
			if l.bad != c.bad {
				t.Fatalf("%d problems, want %d", l.bad, c.bad)
			}
		})
	}
}
