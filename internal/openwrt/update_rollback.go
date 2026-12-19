package openwrt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// A new version may migrate delivery journals on first start. Preserve the
// pre-upgrade set on each original filesystem so a rollback needs no new
// disk space and never moves large histories into a Go buffer or tmpfs.
func (b Backend) prepareUpdateRollback(settings Settings, packageSize int64) (*stagedFiles, error) {
	dir, err := resolveDataDir(b.Root, settings.Storage)
	if err != nil {
		return nil, err
	}
	paths := []string{settingsPath, excludePath}
	for _, name := range activeDataNames {
		paths = append(paths, filepath.Join(dir, name))
	}
	for _, base := range []string{"/etc/rule-bot-client/credentials", "/etc/rule-bot-client/certs"} {
		if err := checkDirectory(b.Root, base); err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(rooted(b.Root, base))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, entry := range entries {
			if !isRollbackDir(entry) {
				paths = append(paths, filepath.Join(base, entry.Name()))
			}
		}
	}
	if err := checkDirectory(b.Root, dir); err != nil {
		return nil, err
	}
	running := serviceRunning(b.Root, "rule-bot-client")
	if err := b.stopAndWait(); err != nil {
		return nil, err
	}
	saved := newStagedFiles()
	abort := func(cause error) (*stagedFiles, error) {
		cleanup := saved.finish(false)
		var restart error
		if running {
			restart = b.startAndConfirm(context.Background())
		}
		return nil, errors.Join(cause, cleanup, restart)
	}
	for _, logical := range paths {
		if err := saved.copyForUpdate(rooted(b.Root, logical)); err != nil {
			return abort(fmt.Errorf("snapshot %s: %w", logical, err))
		}
	}
	if err := b.ensureInstallSpace(packageSize); err != nil {
		return abort(err)
	}
	return saved, nil
}

func (s *stagedFiles) copyForUpdate(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		s.files[path] = ""
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	if availableBytes(filepath.Dir(path)) < uint64(info.Size())+updateSpaceMargin {
		return errors.New("insufficient space for update rollback")
	}
	in, info, err := openManaged(path, false)
	if err != nil {
		return err
	}
	defer in.Close()
	backup, err := s.backupPath(path)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err = io.CopyN(out, in, info.Size()); err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return errors.Join(err, os.Remove(backup))
	}
	s.files[path] = backup
	return nil
}
