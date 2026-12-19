package openwrt

import (
	"context"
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

func newStagedFiles() *stagedFiles {
	return &stagedFiles{dirs: make(map[string]string), files: make(map[string]string)}
}

// Keep the live name present until atomicWrite renames its replacement.
// These small files are never modified in place by the configuration writer.
func (s *stagedFiles) preserve(path string) error {
	if _, ok := s.files[path]; ok {
		return nil
	}
	f, _, err := openManaged(path, false)
	if errors.Is(err, os.ErrNotExist) {
		s.files[path] = ""
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	backup, err := s.backupPath(path)
	if err != nil {
		return err
	}
	if err = os.Link(path, backup); err != nil {
		if err = s.copyForUpdate(path); err != nil {
			return err
		}
	} else {
		s.files[path] = backup
	}
	return nil
}

// A failed first enable must not persist a choice to import history. Never
// discard pre-existing journal contents, even when the checkpoint is missing.
func (s *stagedFiles) trackFirstDelivery(root string, settings Settings) error {
	if !settings.Enabled || !settings.RuleBot.Enabled {
		return nil
	}
	dir, err := resolveDataDir(root, settings.Storage)
	if err != nil {
		return err
	}
	base := rooted(root, filepath.Join(dir, checkpointName))
	if _, err := os.Lstat(base); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.files[base] = ""
	for _, suffix := range []string{".eligible", ".sent"} {
		path := base + suffix
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			s.files[path] = ""
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() != 0 {
			return errors.New("missing delivery checkpoint, restore matching journals")
		}
		if err := s.take(path); err != nil {
			return err
		}
	}
	return nil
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
	backup, err := s.backupPath(path)
	if err != nil {
		return err
	}
	if err := os.Rename(path, backup); err != nil {
		return err
	}
	s.files[path] = backup
	return nil
}

func (s *stagedFiles) backupPath(path string) (string, error) {
	parent := filepath.Dir(path)
	dir := s.dirs[parent]
	if dir == "" {
		var err error
		dir, err = os.MkdirTemp(parent, rollbackDirPrefix)
		if err != nil {
			return "", err
		}
		s.dirs[parent] = dir
	}
	return filepath.Join(dir, filepath.Base(path)), nil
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
			// Renaming two links to the same inode is a no-op.
			if err == nil {
				err = removeManagedFile(backup)
			}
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
	staged := newStagedFiles()
	if err := change(staged, wasRunning); err != nil {
		// A failed health check can leave the new collector running.
		if stopErr := b.stopAndWait(); stopErr != nil {
			return errors.Join(err, fmt.Errorf("rollback could not stop collector: %w", stopErr))
		}
		if rollbackErr := staged.finish(true); rollbackErr != nil {
			return errors.Join(err, fmt.Errorf("rollback failed: %w", rollbackErr))
		}
		if wasRunning {
			return errors.Join(err, b.startAndConfirm(context.Background()))
		}
		return err
	}
	return staged.finish(false)
}
