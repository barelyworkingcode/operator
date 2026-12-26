// Package summary carries the summary/1 provider script for the e2e test.
package summary

import _ "embed"

//go:embed run.sh
var Script []byte
