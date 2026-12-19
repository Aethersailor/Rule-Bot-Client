//go:build !linux

package openwrt

import "os"

func collectorCan(os.FileInfo, os.FileMode) bool                    { return true }
func ensureOwnership(*os.File, os.FileInfo, string, int, int) error { return nil }
