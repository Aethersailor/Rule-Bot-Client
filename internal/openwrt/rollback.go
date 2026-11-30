package openwrt

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const rollbackDirPrefix = ".rule-bot-client-rollback-"

type stagedFiles struct {
	// Each directory stays on its file's filesystem. Renames preserve large
	// lists, ownership and modes without copying the collector's data.
	dirs  map[string]string
	files map[string]string
}

func (s *stagedFiles) take(path string) error {
	if _, taken := s.files[path]; taken {
		return nil
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		s.files[path] = ""
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("cannot stage non-regular file %s", path)
	}
	parent := filepath.Dir(path)
	dir := s.dirs[parent]
	if dir == "" {
		dir, err = os.MkdirTemp(parent, rollbackDirPrefix)
		if err != nil {
			return err
		}
		s.dirs[parent] = dir
	}
	backup := filepath.Join(dir, filepath.Base(path))
	if err := os.Rename(path, backup); err != nil {
		return err
	}
	s.files[path] = backup
	return nil
}

func (s *stagedFiles) finish(rollback bool) error {
	var errs []error
	for path, backup := range s.files {
		var err error
		switch {
		case rollback && backup == "":
			err = removeManagedFile(path)
		case rollback:
			err = os.Rename(backup, path)
		case backup != "":
			err = os.Remove(backup)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	for _, dir := range s.dirs {
		// A failed rollback leaves its original files available for recovery.
		if err := os.Remove(dir); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func isRollbackDir(entry os.DirEntry) bool {
	return entry.IsDir() && strings.HasPrefix(entry.Name(), rollbackDirPrefix)
}

func (b Backend) withStoppedCollector(change func(*stagedFiles, bool) error) error {
	wasRunning := serviceRunning(b.Root, "rule-bot-client")
	if err := b.stopAndWait(); err != nil {
		return err
	}
	staged := &stagedFiles{dirs: make(map[string]string), files: make(map[string]string)}
	if err := change(staged, wasRunning); err != nil {
		// A failed health check can leave the new collector running.
		if stopErr := b.stopAndWait(); stopErr != nil {
			return errors.Join(err, fmt.Errorf("rollback could not stop collector: %w", stopErr))
		}
		if rollbackErr := staged.finish(true); rollbackErr != nil {
			return errors.Join(err, fmt.Errorf("rollback failed: %w", rollbackErr))
		}
		if wasRunning {
			return errors.Join(err, b.runService("start"))
		}
		return err
	}
	return staged.finish(false)
}
