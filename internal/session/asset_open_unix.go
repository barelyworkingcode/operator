//go:build unix

package session

import (
	"os"
	"syscall"
)

// assetOpenFlags opens without blocking, so a file swapped for a FIFO after the stat cannot hold the handler.
const assetOpenFlags = os.O_RDONLY | syscall.O_NONBLOCK
