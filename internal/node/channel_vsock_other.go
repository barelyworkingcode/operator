//go:build !linux

package node

import "errors"

func listenVsock(uint32) (channelListener, error) {
	return nil, errors.New("an AF_VSOCK channel runs only in a Linux guest")
}
