//go:build !unix

package session

import "os"

const assetOpenFlags = os.O_RDONLY
