//go:build !linux

package openwrt

import (
	"errors"
	"os"
)

// Only offline test roots are used on non-Linux hosts.
func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil, ErrBusy
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = f.Close(); _ = os.Remove(path) }, nil
}

func fileIdentity(info os.FileInfo) string { return info.Name() }
