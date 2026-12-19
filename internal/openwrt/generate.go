package openwrt

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Aethersailor/Rule-Bot-Client/internal/client"
)

type generatedConfig struct {
	Config   client.Config
	Adapters map[string]AdapterStatus
}

func buildRuntimeConfig(root string, settings Settings) (generatedConfig, error) {
	if err := ValidateSettings(&settings); err != nil {
		return generatedConfig{}, err
	}
	dataDir, err := resolveDataDir(root, settings.Storage)
	if err != nil {
		return generatedConfig{}, err
	}
	cacheDir := runtimeCacheDir(settings.Storage, dataDir)
	discovered, err := discoverSources(root, settings)
	if err != nil {
		return generatedConfig{}, err
	}
	config := client.Config{
		Generation:               rand.Text(),
		Version:                  client.ConfigVersion,
		Output:                   filepath.ToSlash(filepath.Join(dataDir, "domains.txt")),
		StatusFile:               runtimeStatus,
		RuntimeCacheDir:          cacheDir,
		DomainMode:               client.DomainMode(settings.DomainMode),
		FlushInterval:            client.Duration(mustDuration(settings.FlushInterval)),
		IncludeFailedConnections: settings.IncludeFailedConnections,
		IncludeSingleLabelHosts:  settings.IncludeSingleLabelHosts,
		Instances:                discovered.Instances,
	}
	if settings.RuleBot.Enabled {
		config.RuleBot = client.RuleBotConfig{
			Enabled:      true,
			Endpoint:     settings.RuleBot.Endpoint,
			TokenFile:    ruleBotTokenPath(),
			StateFile:    filepath.ToSlash(filepath.Join(dataDir, "rulebot-state.json")),
			SendExisting: settings.RuleBot.SendExisting,
			ProxyURL:     settings.RuleBot.ProxyURL,
			Privacy: client.RuleBotPrivacyConfig{
				ExcludeFile: excludePath,
			},
		}
		if !settings.RuleBot.TokenSet {
			return generatedConfig{}, errors.New("Rule-Bot is enabled but its token is missing")
		}
	}
	return generatedConfig{Config: config, Adapters: discovered.Adapters}, nil
}

func writeRuntimeConfig(root string, generated generatedConfig) error {
	for i := range generated.Config.Instances {
		instance := &generated.Config.Instances[i]
		if instance.Secret == "" {
			continue
		}
		instance.SecretFile = runtimeBase + "/" + instance.Name + ".secret"
		if err := atomicWrite(rooted(root, instance.SecretFile), []byte(instance.Secret+"\n"), 0o640); err != nil {
			return fmt.Errorf("write runtime controller credential: %w", err)
		}
		instance.Secret = ""
		if err := secureRuntimeReadable(root, instance.SecretFile); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(generated.Config, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicWrite(rooted(root, runtimeConfig), append(data, '\n'), 0o640); err != nil {
		return fmt.Errorf("publish generated config: %w", err)
	}
	return secureRuntimeReadable(root, runtimeConfig)
}

func resolveDataDir(root string, storage Storage) (string, error) {
	var dir string
	switch storage.Mode {
	case StoragePersistent:
		dir = "/etc/rule-bot-client/data"
	case StorageTemporary:
		dir = "/tmp/rule-bot-client/data"
	case StorageExternal:
		dir = path.Clean(storage.ExternalPath)
		if !strings.HasPrefix(dir, "/mnt/") {
			return "", errors.New("external storage must be below /mnt")
		}
		if _, err := externalMount(root, dir); err != nil {
			return "", err
		}
	default:
		return "", errors.New("unsupported storage mode")
	}
	if err := checkDirectory(root, dir); err != nil {
		return "", err
	}
	return dir, nil
}

func externalMount(root, dir string) (string, error) {
	data, err := os.ReadFile(rooted(root, "/proc/mounts"))
	if err != nil {
		return "", err
	}
	var mounted string
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		mount := path.Clean(strings.ReplaceAll(fields[1], "\\040", " "))
		if mount != "/mnt" && !strings.HasPrefix(mount, "/mnt/") {
			continue
		}
		if len(mount) > len(mounted) && (dir == mount || strings.HasPrefix(dir, mount+"/")) {
			mounted = mount
		}
	}
	if mounted == "" {
		return "", fmt.Errorf("external storage %s is not mounted; refusing overlay fallback", dir)
	}
	return mounted, nil
}

// Older releases allowed storing results directly on a mount or in a
// shared folder. Keep that data in place without taking over the directory.
func externalDirectory(root, dir string) (dedicated bool, err error) {
	mount, err := externalMount(root, dir)
	if err != nil {
		return false, err
	}
	for parent := path.Dir(dir); parent != "/"; parent = path.Dir(parent) {
		info, err := os.Lstat(rooted(root, parent))
		if errors.Is(err, os.ErrNotExist) && parent != mount {
			continue
		}
		if err != nil {
			return false, err
		}
		if !collectorCan(info, 1) {
			return false, fmt.Errorf("user nobody cannot traverse external storage parent %s", parent)
		}
	}
	target := rooted(root, dir)
	if dir != mount {
		entries, err := os.ReadDir(target)
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		dedicated = true
		for _, entry := range entries {
			if isRollbackDir(entry) || entry.IsDir() && entry.Name() == ".rule-bot-client-cache" {
				continue
			}
			if entry.Type().IsRegular() && (slices.Contains(activeDataNames, entry.Name()) ||
				strings.HasPrefix(entry.Name(), ".rule-bot-client-rulebot-")) {
				continue
			}
			dedicated = false
			break
		}
		if dedicated {
			return true, nil
		}
	}
	info, err := os.Lstat(target)
	if err != nil {
		return false, err
	}
	if !collectorCan(info, 3) {
		return false, fmt.Errorf("shared directory %s is not writable by nobody; choose a dedicated subdirectory", dir)
	}
	return false, nil
}

func runtimeCacheDir(storage Storage, dataDir string) string {
	switch storage.Mode {
	case StoragePersistent:
		return "/etc/rule-bot-client/cache"
	case StorageTemporary:
		return "/tmp/rule-bot-client/cache"
	default:
		return filepath.ToSlash(filepath.Join(dataDir, ".rule-bot-client-cache"))
	}
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".rule-bot-client-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	ok := false
	defer func() {
		_ = temporary.Close()
		if !ok {
			_ = os.Remove(temporaryPath)
		}
	}()
	if err := temporary.Chmod(mode); err != nil {
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return err
	}
	ok = true
	return nil
}

func mustDuration(value string) time.Duration {
	duration, _ := time.ParseDuration(value)
	return duration
}
