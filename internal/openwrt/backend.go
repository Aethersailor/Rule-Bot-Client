package openwrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Aethersailor/Rule-Bot-Client/internal/client"
)

type Backend struct {
	Root    string
	Testing bool
}

func (b Backend) Dispatch(ctx context.Context, action string, payload []byte) (any, error) {
	if len(payload) > maxRPCRequestBytes {
		return nil, errors.New("request exceeds 4 MiB")
	}
	switch action {
	case "config":
		settings, err := LoadSettings(b.Root)
		return settingsForRead(settings), err
	case "config_edit":
		settings, err := LoadSettings(b.Root)
		return settingsForEditor(settings), err
	case "initialize":
		return b.initialize()
	case "generate":
		return b.generate(ctx)
	case "save":
		var settings Settings
		if err := decodeStrict(payload, &settings); err != nil {
			return nil, err
		}
		return b.save(ctx, settings)
	case "summary":
		return b.status(false)
	case "status":
		return b.status(true)
	case "probe":
		var request struct {
			ID string `json:"id"`
		}
		if err := decodeStrict(payload, &request); err != nil {
			return nil, err
		}
		return b.probe(ctx, request.ID)
	case "domains":
		var request struct {
			Query  string `json:"query"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
			Cursor string `json:"cursor"`
		}
		if err := decodeStrict(payload, &request); err != nil {
			return nil, err
		}
		return b.domains(request.Query, request.Offset, request.Limit, request.Cursor)
	case "export":
		return b.exportDomains()
	case "clear":
		var request struct {
			Confirm   string `json:"confirm"`
			StorageID string `json:"storage_id"`
		}
		if err := decodeStrict(payload, &request); err != nil {
			return nil, err
		}
		if request.Confirm != "CLEAR" {
			return nil, errors.New("clear requires exact confirmation")
		}
		return b.clear(request.StorageID)
	case "logs":
		return b.logs()
	case "service":
		var request struct {
			Action string `json:"action"`
		}
		if err := decodeStrict(payload, &request); err != nil {
			return nil, err
		}
		return b.service(ctx, request.Action)
	case "backup":
		return b.backup(true)
	case "backup_config":
		return b.backupConfig()
	case "backup_download":
		return b.backup(false)
	case "restore_upload":
		var request struct {
			ID string `json:"id"`
		}
		if err := decodeStrict(payload, &request); err != nil {
			return nil, err
		}
		return b.restoreUpload(ctx, request.ID)
	case "restore":
		var request struct {
			Archive string `json:"archive"`
		}
		if err := decodeStrict(payload, &request); err != nil {
			return nil, err
		}
		return b.restore(ctx, request.Archive)
	case "upgrade":
		return b.upgradeInfo()
	case "update_status":
		return b.updateStatus()
	case "update_check":
		return b.checkUpdate(ctx)
	case "update_config":
		var request struct {
			Enabled bool `json:"enabled"`
		}
		if err := decodeStrict(payload, &request); err != nil {
			return nil, err
		}
		return b.setAutomaticUpdates(request.Enabled)
	case "update_start":
		return b.startUpdateWorker()
	case "update_worker":
		return nil, b.runUpdate(ctx)
	case "update_auto":
		return b.autoUpdate(ctx)
	default:
		return nil, errors.New("unsupported fixed action")
	}
}

func decodeStrict(data []byte, destination any) error {
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return fmt.Errorf("invalid request: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("invalid request: multiple JSON values")
	}
	return nil
}

func (b Backend) generate(ctx context.Context) (map[string]any, error) {
	settings, err := LoadSettings(b.Root)
	if err != nil {
		return nil, err
	}
	if !settings.Enabled {
		return map[string]any{"ok": true, "enabled": false}, nil
	}
	generated, err := buildRuntimeConfig(b.Root, settings)
	if err != nil {
		return nil, err
	}
	if _, err := b.initializeSettings(settings); err != nil {
		return nil, err
	}
	if err := writeRuntimeConfig(b.Root, generated); err != nil {
		return nil, err
	}
	if err := b.checkConfig(ctx); err != nil {
		return nil, err
	}
	return map[string]any{
		"ok": true, "enabled": true, "instances": len(generated.Config.Instances),
		"config": runtimeConfig, "adapters": generated.Adapters,
	}, nil
}

func settingsForRead(settings Settings) Settings {
	settings.RuleBot.Endpoint = ""
	settings.RuleBot.ProxyURL = ""
	settings.RuleBot.SensitiveRedacted = true
	settings.RuleBot.ProxyCredentialsSet = false
	return settings
}

func settingsForEditor(settings Settings) Settings {
	proxy, credentialsSet := proxyURLForEditor(settings.RuleBot.ProxyURL)
	settings.RuleBot.ProxyURL = proxy
	settings.RuleBot.SensitiveRedacted = false
	settings.RuleBot.ProxyCredentialsSet = credentialsSet
	return settings
}

func proxyURLForEditor(raw string) (string, bool) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", true
	}
	if parsed.User == nil {
		return raw, false
	}
	parsed.User = nil
	return parsed.String(), true
}

func reconcileSensitiveRuleBot(existing RuleBot, submitted *RuleBot) {
	if submitted.SensitiveRedacted {
		submitted.Endpoint = existing.Endpoint
		submitted.ProxyURL = existing.ProxyURL
	} else if submitted.ProxyCredentialsSet {
		visibleProxy, credentialsSet := proxyURLForEditor(existing.ProxyURL)
		if credentialsSet && submitted.ProxyURL == visibleProxy {
			submitted.ProxyURL = existing.ProxyURL
		}
	}
	submitted.SensitiveRedacted = false
	submitted.ProxyCredentialsSet = false
}

func validateSecret(value string) error {
	if len(value) > 4096 {
		return errors.New("value exceeds 4096 bytes")
	}
	if strings.TrimSpace(value) == "" || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\r\n\x00") {
		return errors.New("value must be non-empty and contain no surrounding whitespace or control lines")
	}
	for index := 0; index < len(value); index++ {
		if value[index] < 0x20 || value[index] == 0x7f {
			return errors.New("value contains an HTTP control character")
		}
	}
	return nil
}

func removeManagedFile(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (b Backend) checkConfig(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.Testing || (b.Root != "" && b.Root != "/") {
		return nil
	}
	cfg, err := client.LoadConfig(runtimeConfig)
	if err == nil {
		err = client.CheckConfig(cfg)
	}
	return err
}

func (b Backend) runService(action string) error {
	switch action {
	case "start", "stop", "restart", "reload":
	default:
		return errors.New("invalid service action")
	}
	if b.Testing || (b.Root != "" && b.Root != "/") {
		return nil
	}
	output, err := exec.Command("/etc/init.d/rule-bot-client", action).CombinedOutput()
	if err != nil {
		return fmt.Errorf("service %s failed: %w %s", action, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func (b Backend) startAndConfirm(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.Testing || (b.Root != "" && b.Root != "/") {
		// Offline roots have no init.d script. Run the same generation step.
		_, err := b.generate(ctx)
		return err
	}
	startedAfter := time.Now()
	if err := b.runService("start"); err != nil {
		return err
	}
	return b.confirmHealthy(startedAfter)
}

func (b Backend) confirmHealthy(startedAfter time.Time) error {
	if b.Testing || (b.Root != "" && b.Root != "/") {
		return nil
	}
	// init.d generates a new config synchronously at each start. Capture
	// that generation once so a concurrent restart cannot pass this check.
	var published struct {
		Generation string `json:"generation"`
	}
	data, err := os.ReadFile(runtimeConfig)
	if err != nil {
		return fmt.Errorf("read generated runtime configuration: %w", err)
	}
	if err := json.Unmarshal(data, &published); err != nil {
		return fmt.Errorf("read published generation: %w", err)
	}
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if serviceRunning(b.Root, "rule-bot-client") {
			data, err := readReport(runtimeStatus)
			if err == nil && runtimeStatusIsFresh(data, startedAfter, time.Now(), published.Generation) {
				return nil
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("service did not publish a fresh ready status for the published configuration")
}

func runtimeStatusIsFresh(data []byte, startedAfter, now time.Time, generation string) bool {
	var status struct {
		Generation string    `json:"generation"`
		Ready      *bool     `json:"ready"`
		StartedAt  time.Time `json:"started_at"`
		UpdatedAt  time.Time `json:"updated_at"`
	}
	if json.Unmarshal(data, &status) != nil || status.StartedAt.IsZero() || status.UpdatedAt.IsZero() {
		return false
	}
	// A rolled-back legacy package publishes neither field. Never accept
	// a legacy status for a new config, or a shutdown report (ready=false).
	if status.Generation != generation {
		return false
	}
	if generation == "" && status.Ready != nil || generation != "" && (status.Ready == nil || !*status.Ready) {
		return false
	}
	if status.StartedAt.Before(startedAfter) || status.UpdatedAt.Before(status.StartedAt) {
		return false
	}
	age := now.Sub(status.UpdatedAt)
	return age >= -2*time.Second && age < 15*time.Second
}

func readReport(path string) ([]byte, error) {
	f, _, err := openManaged(path, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxRPCRequestBytes))
}

func (b Backend) status(details bool) (ServiceStatus, error) {
	settings, err := LoadSettings(b.Root)
	if err != nil {
		return ServiceStatus{}, err
	}
	status := ServiceStatus{
		Version: 1, InstalledVersion: client.BuildVersion, GeneratedAt: time.Now().UTC(), Config: settingsForRead(settings),
		Service: "stopped", Adapters: map[string]AdapterStatus{}, Runtime: map[string]any{},
		Output: map[string]any{}, RuleBot: map[string]any{"enabled": settings.RuleBot.Enabled}, Storage: map[string]any{"mode": settings.Storage.Mode},
	}
	if serviceRunning(b.Root, "rule-bot-client") {
		status.Service = "running"
	}
	if details {
		discovered, discoverErr := discoverSources(b.Root, settings)
		status.Adapters = discovered.Adapters
		if discoverErr != nil {
			status.DiscoveryError = discoverErr.Error()
		}
	}
	if data, readErr := readReport(rooted(b.Root, runtimeStatus)); readErr == nil {
		_ = json.Unmarshal(data, &status.Runtime)
	}
	dataDir, storageErr := resolveDataDir(b.Root, settings.Storage)
	if storageErr != nil {
		status.Storage["available"] = false
		status.Storage["error"] = storageErr.Error()
		return status, nil
	}
	status.Storage["available"] = true
	status.Storage["path"] = dataDir
	status.Storage["free_bytes"] = availableBytes(rooted(b.Root, dataDir))
	outputPath := rooted(b.Root, filepath.ToSlash(filepath.Join(dataDir, "domains.txt")))
	if info, statErr := os.Lstat(outputPath); statErr == nil && info.Mode().IsRegular() {
		status.Output["path"] = filepath.ToSlash(filepath.Join(dataDir, "domains.txt"))
		status.Output["bytes"] = info.Size()
		status.Output["exists"] = true
	} else {
		status.Output["exists"] = false
	}
	if !details {
		return status, nil
	}
	statePath := rooted(b.Root, filepath.ToSlash(filepath.Join(dataDir, "rulebot-state.json")))
	if data, readErr := readReport(statePath); readErr == nil {
		var state map[string]any
		if json.Unmarshal(data, &state) == nil {
			status.RuleBot["state"] = state
		}
	}
	return status, nil
}

func (b Backend) probe(ctx context.Context, id string) (client.ProbeResult, error) {
	if !sourceIDPattern.MatchString(id) {
		return client.ProbeResult{}, errors.New("invalid source ID")
	}
	settings, err := LoadSettings(b.Root)
	if err != nil {
		return client.ProbeResult{}, err
	}
	for _, source := range settings.Sources {
		if source.ID != id || !source.Enabled {
			continue
		}
		instance, _, err := discoverSource(b.Root, source)
		if err != nil {
			return client.ProbeResult{}, err
		}
		if b.Root != "" && b.Root != "/" {
			return client.ProbeResult{}, errors.New("probe is unavailable in an offline test root")
		}
		return client.ProbeController(ctx, *instance)
	}
	return client.ProbeResult{}, errors.New("enabled source is not currently discoverable")
}

func (b Backend) logs() (map[string]any, error) {
	if b.Testing || (b.Root != "" && b.Root != "/") {
		return map[string]any{"lines": ""}, nil
	}
	output, err := exec.Command("/sbin/logread", "-e", "rule-bot-client", "-l", "200").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("read logs: %w", err)
	}
	if len(output) > 256<<10 {
		output = output[len(output)-(256<<10):]
	}
	return map[string]any{"lines": string(output)}, nil
}

func (b Backend) service(ctx context.Context, action string) (map[string]any, error) {
	unlock, err := b.lockMutation()
	if err != nil {
		return nil, err
	}
	defer unlock()
	switch action {
	case "stop":
		err = b.stopAndWait()
	case "start", "restart", "reload":
		settings, loadErr := LoadSettings(b.Root)
		if loadErr != nil {
			return nil, loadErr
		}
		if !settings.Enabled {
			return nil, errors.New("enable collection before starting the service")
		}
		if action != "start" || !serviceRunning(b.Root, "rule-bot-client") {
			if err := b.checkCandidate(settings, nil, settings.Storage); err != nil {
				return nil, fmt.Errorf("service preflight failed: %w", err)
			}
			if action != "start" {
				if err := b.stopAndWait(); err != nil {
					return nil, err
				}
			}
			err = b.startAndConfirm(ctx)
		}
	default:
		return nil, errors.New("invalid service action")
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "action": action}, nil
}

func (b Backend) upgradeInfo() (map[string]any, error) {
	keepPath := rooted(b.Root, "/lib/upgrade/keep.d/rule-bot-client")
	keep, err := os.ReadFile(keepPath)
	if err != nil {
		return nil, err
	}
	manager := "none"
	arch := ""
	if _, err := os.Stat(rooted(b.Root, "/usr/bin/apk")); err == nil {
		manager = "apk"
		if architectures, archErr := readAPKArchitectures(b.Root); archErr == nil {
			arch = architectures[0]
		} else {
			arch = readOpenWrtReleaseValue(b.Root, "DISTRIB_ARCH")
		}
	} else if _, err := os.Stat(rooted(b.Root, "/bin/opkg")); err == nil {
		manager = "opkg"
		if b.Root == "" || b.Root == "/" {
			output, _ := exec.Command("/bin/opkg", "print-architecture").Output()
			arch = strings.TrimSpace(string(output))
		}
	}
	required := []string{"/etc/config/rule_bot_client", "/etc/rule-bot-client/credentials/", "/etc/rule-bot-client/certs/", "/etc/rule-bot-client/exclude.list", "/etc/rule-bot-client/data/", "/etc/rule-bot-client/recover.sh"}
	missing := []string{}
	for _, path := range required {
		if !strings.Contains(string(keep), path) {
			missing = append(missing, path)
		}
	}
	return map[string]any{"package_manager": manager, "architecture": arch, "keep_list": string(keep), "complete": len(missing) == 0, "missing": missing}, nil
}
