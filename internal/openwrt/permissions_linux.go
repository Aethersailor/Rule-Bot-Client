package openwrt

import (
	"errors"
	"os"
	"syscall"
)

func collectorCan(info os.FileInfo, permissions os.FileMode) bool {
	stat := info.Sys().(*syscall.Stat_t)
	switch {
	case stat.Uid == collectorID:
		return info.Mode()>>6&permissions == permissions
	case stat.Gid == collectorID:
		return info.Mode()>>3&permissions == permissions
	default:
		return info.Mode()&permissions == permissions
	}
}

func ensureOwnership(f *os.File, info os.FileInfo, root string, owner, group int) error {
	stat := info.Sys().(*syscall.Stat_t)
	if info.Mode().IsRegular() && stat.Nlink != 1 {
		return errors.New("refusing to change permissions on a hard-linked file")
	}
	if (root == "" || root == "/") && (int(stat.Uid) != owner || int(stat.Gid) != group) {
		return f.Chown(owner, group)
	}
	return nil
}
