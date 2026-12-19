package openwrt

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	collectorID   = 65534 // procd user nobody, group nogroup
	runtimeBase   = "/var/run/rule-bot-client"
	runtimeConfig = runtimeBase + "/config.json"
	runtimeStatus = runtimeBase + "/status/status.json"
	excludePath   = "/etc/rule-bot-client/exclude.list"
)

func (b Backend) initialize() (map[string]any, error) {
	settings, err := b.loadValidatedSettings()
	if err != nil {
		return nil, err
	}
	return b.initializeSettings(settings)
}

func (b Backend) loadValidatedSettings() (Settings, error) {
	settings, err := LoadSettings(b.Root)
	if err == nil {
		err = ValidateSettings(&settings)
	}
	if err != nil {
		return Settings{}, fmt.Errorf("initialize schema: %w", err)
	}
	return settings, nil
}

func (b Backend) initializeSettings(settings Settings) (map[string]any, error) {
	if err := prepareDirectories(b.Root, settings.Storage); err != nil {
		return nil, err
	}
	// Do not normalize an existing UCI file on every boot. It may contain
	// user comments and options added by other package versions.
	for _, file := range []struct {
		path  string
		mode  os.FileMode
		group int
	}{
		{settingsPath, 0o600, 0},
		{excludePath, 0o640, collectorID},
	} {
		path := rooted(b.Root, file.path)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			var data []byte
			if file.path == settingsPath {
				data = RenderUCI(settingsUCI(settings))
			}
			if err := atomicWrite(path, data, file.mode); err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		if err := securePath(b.Root, file.path, false, 0, file.group, file.mode); err != nil {
			return nil, err
		}
	}
	if err := secureCredentialFiles(b.Root); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "schema_version": SchemaVersion}, nil
}

// OpenWrt may link /var to /tmp. Below /var/run and in managed storage,
// never follow a symlink to create directories or change file ownership.
func checkDirectory(root, logical string) error {
	base := "/"
	if strings.HasPrefix(logical, "/var/run/") {
		base = "/var/run/"
	}
	for _, part := range strings.Split(strings.TrimPrefix(logical, base), "/") {
		base = filepath.ToSlash(filepath.Join(base, part))
		info, err := os.Lstat(rooted(root, base))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s is not a real directory", base)
		}
	}
	return nil
}

// Use the verified descriptor for reads and metadata changes. Files under
// collector-writable directories may be replaced between lookups.
func openManaged(path string, directory bool) (*os.File, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if directory && !info.IsDir() || !directory && !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("unexpected file type at %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		f.Close()
		return nil, nil, fmt.Errorf("managed path %s changed during access", path)
	}
	return f, current, nil
}

func securePath(root, logical string, directory bool, owner, group int, mode os.FileMode) error {
	f, current, err := openManaged(rooted(root, logical), directory)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := ensureOwnership(f, current, root, owner, group); err != nil {
		return fmt.Errorf("set ownership of %s: %w", logical, err)
	}
	if current.Mode().Perm() != mode {
		return f.Chmod(mode)
	}
	return nil
}

func managedDirectory(root, logical string, owner, group int, mode os.FileMode) error {
	if err := checkDirectory(root, logical); err != nil {
		return err
	}
	if err := os.MkdirAll(rooted(root, logical), mode); err != nil {
		return err
	}
	return securePath(root, logical, true, owner, group, mode)
}

func ensureRuntimeBase(root string) error {
	return managedDirectory(root, runtimeBase, 0, collectorID, 0o750)
}

func prepareDirectories(root string, storage Storage) error {
	dataDir, err := resolveDataDir(root, storage)
	if err != nil {
		return err
	}
	if err := checkDirectory(root, "/etc/config"); err != nil {
		return err
	}
	// /etc/config is shared with the system and other packages.
	if err := os.MkdirAll(rooted(root, "/etc/config"), 0o755); err != nil {
		return err
	}
	if err := ensureRuntimeBase(root); err != nil {
		return err
	}
	if storage.Mode == StorageTemporary {
		// MkdirAll alone would leave a root:root 0750 parent that nobody
		// cannot traverse even if it owns the data and cache directories.
		if err := managedDirectory(root, "/tmp/rule-bot-client", 0, collectorID, 0o750); err != nil {
			return err
		}
	}
	dedicated := true
	if storage.Mode == StorageExternal {
		dedicated, err = externalDirectory(root, dataDir)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(rooted(root, dataDir)), 0o755); err != nil {
			return err
		}
	}
	for _, dir := range []struct {
		path         string
		owner, group int
		mode         os.FileMode
	}{
		{"/etc/rule-bot-client", 0, 0, 0o755},
		{"/etc/rule-bot-client/credentials", 0, collectorID, 0o750},
		{"/etc/rule-bot-client/certs", 0, collectorID, 0o750},
		{runtimeBase + "/status", collectorID, collectorID, 0o750},
		{runtimeBase + "/rpc", 0, 0, 0o700},
		{dataDir, collectorID, collectorID, 0o750},
		{runtimeCacheDir(storage, dataDir), collectorID, collectorID, 0o750},
	} {
		if dir.path == dataDir && !dedicated {
			continue
		}
		if err := managedDirectory(root, dir.path, dir.owner, dir.group, dir.mode); err != nil {
			return err
		}
	}
	for _, name := range activeDataNames {
		logical := filepath.ToSlash(filepath.Join(dataDir, name))
		if err := secureRuntimeWritable(root, logical); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func secureCredentialFiles(root string) error {
	for _, logical := range []string{"/etc/rule-bot-client/credentials", "/etc/rule-bot-client/certs"} {
		entries, err := os.ReadDir(rooted(root, logical))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if isRollbackDir(entry) {
				continue
			}
			if err := secureRuntimeReadable(root, filepath.ToSlash(filepath.Join(logical, entry.Name()))); err != nil {
				return err
			}
		}
	}
	return nil
}

func secureRuntimeReadable(root, logical string) error {
	return securePath(root, logical, false, 0, collectorID, 0o640)
}

func secureRuntimeWritable(root, logical string) error {
	return securePath(root, logical, false, collectorID, collectorID, 0o600)
}
