package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"barelyworkingcode/operator/internal/cli"
	"barelyworkingcode/operator/internal/cli/base"
)

var (
	spanRe     = regexp.MustCompile("`(op [^`]*)`")
	exampleEnd = regexp.MustCompile("[|;#>`]|&&")
)

// cliExamples checks every `op ...` example in docs/CLI.md against the verb table of op help:
// the verb, its sub-verb and each --flag must exist. Positional words are not checked.
func (l *linter) cliExamples() {
	const rel = "docs/CLI.md"
	src, err := os.ReadFile(filepath.Join(l.root, rel))
	if err != nil {
		l.fail(rel, 0, "%v", err)
		return
	}
	top := cli.Verbs(base.Deps{})
	fenced := false
	for i, ln := range strings.Split(string(src), "\n") {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			trim = strings.TrimPrefix(trim, "$ ")
			if trim == "op" || strings.HasPrefix(trim, "op ") {
				l.cliExample(rel, i+1, trim, top)
			}
			continue
		}
		for _, m := range spanRe.FindAllStringSubmatch(ln, -1) {
			l.cliExample(rel, i+1, m[1], top)
		}
	}
}

func (l *linter) cliExample(rel string, line int, text string, top []base.Verb) {
	if loc := exampleEnd.FindStringIndex(text); loc != nil {
		text = text[:loc[0]]
	}
	words := strings.Fields(text)[1:]
	if len(words) == 0 {
		return
	}
	if usagePlaceholder(words[0]) {
		return
	}
	v, ok := findVerb(top, words[0])
	if !ok {
		l.fail(rel, line, "op %s: not a verb of op help", words[0])
		return
	}
	path := "op " + v.Name
	rest := words[1:]
	for len(v.Subs) > 0 && len(rest) > 0 && !usagePlaceholder(rest[0]) && !strings.HasPrefix(rest[0], "-") {
		sub, ok := findVerb(v.Subs, rest[0])
		if !ok {
			l.fail(rel, line, "%s %s: not a verb of op help", path, rest[0])
			return
		}
		v, path, rest = sub, path+" "+sub.Name, rest[1:]
	}
	for i := 0; i < len(rest); i++ {
		w := rest[i]
		if w == "--" {
			return
		}
		if !strings.HasPrefix(w, "--") {
			continue
		}
		name, _, hasVal := strings.Cut(w, "=")
		if usagePlaceholder(name) || name == base.JSONFlag.Name {
			continue
		}
		f, ok := flagOf(v, name)
		if !ok {
			l.fail(rel, line, "%s %s: not a flag of op help %s", path, name, strings.TrimPrefix(path, "op "))
			continue
		}
		if f.Value != "" && !hasVal {
			i++ // the next word is the flag's value, even when it starts with --
		}
	}
}

func findVerb(vs []base.Verb, name string) (base.Verb, bool) {
	for _, v := range vs {
		if v.Name == name {
			return v, true
		}
	}
	return base.Verb{}, false
}

func usagePlaceholder(w string) bool {
	return strings.HasPrefix(w, "<") || strings.HasPrefix(w, "[") || strings.Contains(w, "|") || strings.Contains(w, "...")
}

func flagOf(v base.Verb, name string) (base.Flag, bool) {
	for _, f := range v.Flags {
		if f.Name == name {
			return f, true
		}
	}
	return base.Flag{}, false
}
