//go:build !linux && !windows

package client

import "os"

func openLockedOutput(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
}
