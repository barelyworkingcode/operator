# Verb tests

One file per leaf verb: `e2e/verbs/<clipkg>/<verb>_test.go`. `<clipkg>` is the folder under `internal/cli/`; `version` and `help`
live in `meta`. Sub-verbs join with `_`: `e2e/verbs/topic/topic_new_test.go`.

```go
// Package meta holds the verb tests of internal/cli (version, help) and internal/cli/whoami.
package meta

// verb: whoami
// owns: internal/cli/whoami/
```

- Header lines come before the first declaration: `// verb: <leaf verb as typed>` and `// owns: <path>[, <path>...]`
  (read the verb's code for its owned files).
- `Test<Verb>OK` (happy path only; `Test<Verb>Fails` is retired except evidence-backed ones and the one role test per row — check refusals by code inspection, docs/testing.md §1).
- Keep net new test lines to about 150 per slice (new or extended tests); ask the planner before exceeding it.
- Any further test has `// evidence: <real usage or bug, with a link or commit>` in its doc comment and is a happy path.
- Assert on exit codes, `--json` fields op itself writes, and files and state op owns. Never on model reply text.
- Every test calls `t.Parallel()` unless it changes node-wide state; a comment says why.
- No `t.Skip`. A missing dependency is a failure.
- Run: `go run ./e2e/cmd/optest run --pkg ./e2e/verbs/...` (the `...` pattern is expanded on the host with `go list`).
