//go:build !darwin

package node

import "context"

func startByService(context.Context, string) (Info, bool, error) { return Info{}, false, nil }
