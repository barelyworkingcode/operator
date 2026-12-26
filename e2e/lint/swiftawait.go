package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var swiftTestDirs = []string{"apps/native/Tests", "apps/native/App/UITests-iOS"}

// XCTest's assertion arguments are autoclosures that cannot be async, so an `await` inside one does not compile.
var swiftAwaitRe = regexp.MustCompile(`\bXCT[A-Za-z]*\([^)]*\bawait\b`)

// swiftAwait fails a Swift test line that awaits inside an XCT assertion's call.
func (l *linter) swiftAwait() {
	for _, d := range swiftTestDirs {
		filepath.WalkDir(filepath.Join(l.root, d), func(p string, de fs.DirEntry, err error) error {
			if err != nil || de.IsDir() || !strings.HasSuffix(p, ".swift") {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(l.root, p)
			for i, ln := range strings.Split(string(src), "\n") {
				if swiftAwaitRe.MatchString(ln) {
					l.fail(filepath.ToSlash(rel), i+1, "await inside an XCT assertion's autoclosure does not compile: bind the awaited value with let first")
				}
			}
			return nil
		})
	}
}
