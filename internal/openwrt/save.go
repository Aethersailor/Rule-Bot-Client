package openwrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Aethersailor/Rule-Bot-Client/internal/client"
)

func (b Backend) save(ctx context.Context, candidate Settings) (SaveResponse, error) {
	unlock, err := b.lockMutation()
	if err != nil {
		return SaveResponse{}, err
	}
	defer unlock()
	existing, err := LoadSettings(b.Root)
	if err != nil {
		return SaveResponse{}, err
	}
	if candidate.Revision != "" && candidate.Revision != existing.Revision {
		return SaveResponse{}, ErrConfigConflict
	}
	reconcileSensitiveRuleBot(existing.RuleBot, &candidate.RuleBot)
	if err := ValidateSettings(&candidate); err != nil {
		return SaveResponse{}, err
	}
	edits, err := planCredentials(b.Root, existing, &candidate)
	if err != nil {
		return SaveResponse{}, err
	}
	uciChanged := existing.Revision == "new" || !bytes.Equal(RenderUCI(settingsUCI(candidate)), RenderUCI(settingsUCI(existing)))
	if !uciChanged && len(edits) == 0 {
		return SaveResponse{OK: true, Config: settingsForEditor(existing)}, nil
	}
	// A page opened before the upgrade must reload before it can overwrite
	// another editor's work. A first-time setup has no prior config to lose.
	if candidate.Revision == "" && existing.Revision != "new" {
		return SaveResponse{}, ErrConfigConflict
	}
	var uci []byte
	if uciChanged {
		uci, err = renderSettings(b.Root, candidate)
		if err != nil {
			return SaveResponse{}, err
		}
	}
	if err := b.checkCandidate(candidate, edits, existing.Storage); err != nil {
		return SaveResponse{}, fmt.Errorf("candidate preflight failed: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return SaveResponse{}, err
	}

	var saved Settings
	err = b.withStoppedCollector(func(staged *stagedFiles, _ bool) error {
		// The old sender rereads its token on every retry. No credential
		// may be changed until procd confirms the process has exited.
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := staged.trackFirstDelivery(b.Root, candidate); err != nil {
			return err
		}
		for _, path := range []string{runtimeConfig, runtimeBase + "/openclash.secret", runtimeBase + "/nikki.secret"} {
			if err := staged.take(rooted(b.Root, path)); err != nil {
				return err
			}
		}
		for path, data := range edits {
			target := rooted(b.Root, path)
			if data == nil {
				if err := staged.take(target); err != nil {
					return err
				}
				continue
			}
			if err := staged.preserve(target); err != nil {
				return err
			}
			if err := atomicWrite(target, data, 0o640); err != nil {
				return err
			}
			if err := secureRuntimeReadable(b.Root, path); err != nil {
				return err
			}
		}
		if uciChanged {
			target := rooted(b.Root, settingsPath)
			if err := staged.preserve(target); err != nil {
				return err
			}
			if err := atomicWrite(target, uci, 0o600); err != nil {
				return fmt.Errorf("commit UCI candidate: %w", err)
			}
		}
		if candidate.Enabled {
			target := rooted(b.Root, excludePath)
			if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
				if err := staged.take(target); err != nil {
					return err
				}
			}
			if err := b.startAndConfirm(ctx); err != nil {
				return err
			}
		}
		saved, err = LoadSettings(b.Root)
		return err
	})
	if err != nil {
		return SaveResponse{}, err
	}
	return SaveResponse{OK: true, Changed: true, Config: settingsForEditor(saved)}, nil
}

// A nil value means removal. Presence flags on the submitted page are
// display hints, never authority to reuse another controller's credentials.
type credentialEdits map[string][]byte

func planCredentials(root string, existing Settings, candidate *Settings) (credentialEdits, error) {
	for _, dir := range []string{"/etc/config", "/etc/rule-bot-client/credentials", "/etc/rule-bot-client/certs"} {
		if err := checkDirectory(root, dir); err != nil {
			return nil, err
		}
	}
	edits := make(credentialEdits)
	plan := func(logical, value string, keep bool) (bool, error) {
		path := rooted(root, logical)
		info, err := os.Lstat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		if info != nil && !info.Mode().IsRegular() {
			return false, fmt.Errorf("credential %s is not a regular file", logical)
		}
		if value == "" {
			if info != nil && !keep {
				edits[logical] = nil
			}
			return keep && info != nil && info.Size() > 0, nil
		}
		data := []byte(value + "\n")
		if info != nil && info.Size() == int64(len(data)) {
			current, err := os.ReadFile(path)
			if err != nil {
				return false, err
			}
			if bytes.Equal(current, data) {
				return true, nil
			}
		}
		edits[logical] = data
		return true, nil
	}
	previous := make(map[string]Source)
	for _, source := range existing.Sources {
		previous[source.ID] = source
	}
	for i := range candidate.Sources {
		source := &candidate.Sources[i]
		old, known := previous[source.ID]
		delete(previous, source.ID)
		if source.Secret != "" {
			if err := validateSecret(source.Secret); err != nil {
				return nil, fmt.Errorf("source %q secret: %w", source.ID, err)
			}
		}
		var err error
		source.SecretSet, err = plan(sourceSecretPath(source.ID), source.Secret, known && old.Type == source.Type && !source.ClearSecret)
		if err != nil {
			return nil, err
		}
		source.CASet, err = plan(sourceCAPath(source.ID), strings.TrimSpace(source.CAPEM), known && old.Type == source.Type && !source.ClearCA)
		if err != nil {
			return nil, err
		}
		if source.CASet && source.InsecureSkipVerify {
			return nil, fmt.Errorf("source %q cannot combine custom CA with skip verify", source.ID)
		}
	}
	for id := range previous {
		for _, path := range []string{sourceSecretPath(id), sourceCAPath(id)} {
			if _, err := plan(path, "", false); err != nil {
				return nil, err
			}
		}
	}
	bot := &candidate.RuleBot
	if bot.Token != "" {
		if err := validateSecret(bot.Token); err != nil {
			return nil, fmt.Errorf("Rule-Bot token: %w", err)
		}
	}
	var err error
	bot.TokenSet, err = plan(ruleBotTokenPath(), bot.Token, !bot.ClearToken)
	if err != nil {
		return nil, err
	}
	if bot.Enabled && !bot.TokenSet {
		return nil, errors.New("Rule-Bot mode requires a token")
	}
	return edits, nil
}

// Validate the actual collector configuration before stopping a healthy
// service. Only changed credentials need copies in this private tmpfs tree.
func (b Backend) checkCandidate(candidate Settings, edits credentialEdits, previous Storage) (err error) {
	if candidate.Storage.Mode == StorageExternal && (candidate.Enabled || candidate.Storage != previous) {
		dir, err := resolveDataDir(b.Root, candidate.Storage)
		if err != nil {
			return err
		}
		dedicated, err := externalDirectory(b.Root, dir)
		if err != nil {
			return err
		}
		if !dedicated && candidate.Storage != previous {
			return errors.New("choose a dedicated subdirectory on the external mount")
		}
	}
	if !candidate.Enabled {
		return nil
	}
	generated, err := buildRuntimeConfig(b.Root, candidate)
	if err != nil {
		return err
	}
	cfg := generated.Config
	dir, err := os.MkdirTemp(rooted(b.Root, runtimeBase), ".check-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	for logical, data := range edits {
		if data != nil {
			if err := os.WriteFile(filepath.Join(dir, filepath.Base(logical)), data, 0o600); err != nil {
				return err
			}
		}
	}
	input := func(logical string) string {
		if logical == "" {
			return ""
		}
		if edits[logical] != nil {
			return filepath.Join(dir, filepath.Base(logical))
		}
		return rooted(b.Root, logical)
	}
	for i := range cfg.Instances {
		instance := &cfg.Instances[i]
		instance.SecretFile = input(instance.SecretFile)
		instance.TLS.CAFile = input(instance.TLS.CAFile)
	}
	if cfg.RuleBot.Enabled {
		cfg.RuleBot.TokenFile = input(cfg.RuleBot.TokenFile)
		exclude := input(cfg.RuleBot.Privacy.ExcludeFile)
		if info, err := os.Lstat(exclude); errors.Is(err, os.ErrNotExist) {
			// initialize creates an empty list on first use.
			exclude = ""
		} else if err != nil {
			return err
		} else if !info.Mode().IsRegular() {
			return errors.New("exclude.list must be a regular file")
		}
		cfg.RuleBot.Privacy.ExcludeFile = exclude
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	cfg, err = client.LoadConfig(path)
	if err != nil {
		return err
	}
	return client.CheckConfig(cfg)
}
