//go:build !darwin && !linux

package repair

import (
	"context"
	"time"
)

func platformUnsupported() string { return "op node repair runs on macOS and Linux" }

func stopNode(context.Context, int, time.Duration) stopResult { return stopResult{} }

func holders(string) []int { return nil }
