// Package tts carries the tts/1 provider script for the e2e test.
package tts

import _ "embed"

//go:embed run.sh
var Script []byte
