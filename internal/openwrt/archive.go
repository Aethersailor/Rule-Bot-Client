package openwrt

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type backupEntry struct {
	data []byte
	mode os.FileMode
}

type parsedBackup struct {
	entries    map[string]backupEntry
	activeData map[string][]byte
	configOnly bool
}

const backupConfigEntry = "etc/config/rule_bot_client"

// Older restore code rejects unknown entries, so it cannot mistake this
// archive for a full backup with an intentionally empty data directory.
const configOnlyEntry = "config-only-v1"
const checkpointName = "rulebot-state.json"

// The collector publishes the checkpoint after flushing the files it indexes.
// Copy it first so the archived files contain at least the committed prefixes.
var activeDataNames = []string{checkpointName, "domains.txt", checkpointName + ".sent", checkpointName + ".eligible"}

func (b Backend) backup(legacyRPC bool) (map[string]any, error) {
	return b.downloadBackup(legacyRPC, false)
}

func (b Backend) backupConfig() (map[string]any, error) {
	return b.downloadBackup(false, true)
}

func (b Backend) downloadBackup(legacyRPC, configOnly bool) (map[string]any, error) {
	unlock, err := b.lockMutation()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := os.Stat(rooted(b.Root, "/"+backupConfigEntry)); err != nil {
		return nil, err
	}
	archive, err := b.createBackup(configOnly)
	if err != nil {
		return nil, err
	}
	if legacyRPC && base64.StdEncoding.EncodedLen(len(archive))+len(`{"archive":""}`) > maxRPCRequestBytes {
		return nil, errors.New("encoded backup exceeds the 4 MiB restore request limit")
	}
	prefix := "rule-bot-client-backup-"
	if configOnly {
		prefix = "rule-bot-client-config-"
	}
	return map[string]any{
		"filename": prefix + time.Now().UTC().Format("20060102T150405Z") + ".tar.gz",
		"sha256":   sha256Hex(archive), "size": len(archive), "archive": base64.StdEncoding.EncodeToString(archive),
	}, nil
}

func (b Backend) createBackup(configOnly bool) ([]byte, error) {
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	remaining := int64(maxBackupBytes)
	paths := []string{
		"/" + backupConfigEntry, "/etc/rule-bot-client/credentials", "/etc/rule-bot-client/certs",
		"/etc/rule-bot-client/exclude.list", "/etc/rule-bot-client/recover.sh",
	}
	if configOnly {
		if err := tarWriter.WriteHeader(&tar.Header{Name: configOnlyEntry, Typeflag: tar.TypeReg, Mode: 0o600}); err != nil {
			return nil, err
		}
	} else {
		paths = append(paths, "/etc/rule-bot-client/data")
	}
	for _, logical := range paths {
		if err := addBackupPath(tarWriter, b.Root, logical, strings.TrimPrefix(filepath.ToSlash(logical), "/"), &remaining); err != nil {
			return nil, err
		}
	}
	dataDir := "/etc/rule-bot-client/data"
	if !configOnly {
		settings, err := LoadSettings(b.Root)
		if err != nil {
			return nil, err
		}
		dataDir, err = resolveDataDir(b.Root, settings.Storage)
		if err != nil {
			return nil, err
		}
	}
	if dataDir != "/etc/rule-bot-client/data" {
		for _, name := range activeDataNames {
			if err := addBackupPath(tarWriter, b.Root, filepath.ToSlash(filepath.Join(dataDir, name)), "active-data/"+name, &remaining); err != nil {
				return nil, err
			}
		}
	}
	if err := tarWriter.Close(); err != nil {
		return nil, err
	}
	if err := gzipWriter.Close(); err != nil {
		return nil, err
	}
	if buffer.Len() > maxBackupBytes {
		return nil, errors.New("backup exceeds 4 MiB; download domains separately or reduce retained data")
	}
	return buffer.Bytes(), nil
}

func addBackupPath(writer *tar.Writer, root, logical, archiveName string, remaining *int64) error {
	if strings.HasSuffix(filepath.Base(logical), ".dedupe-cache") {
		return nil
	}
	path := rooted(root, logical)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink in backup: %s", logical)
	}
	if info.IsDir() {
		persistentData := archiveName == "etc/rule-bot-client/data"
		if persistentData {
			if err := addBackupPath(writer, root, logical+"/"+checkpointName, archiveName+"/"+checkpointName, remaining); err != nil {
				return err
			}
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if isRollbackDir(entry) {
				continue
			}
			if persistentData && (entry.Name() == checkpointName || strings.HasPrefix(entry.Name(), ".rule-bot-client-rulebot-")) {
				continue
			}
			if err := addBackupPath(writer, root, filepath.ToSlash(filepath.Join(logical, entry.Name())), filepath.ToSlash(filepath.Join(archiveName, entry.Name())), remaining); err != nil {
				return err
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing special file in backup: %s", logical)
	}
	if !allowedBackupName(archiveName) {
		return fmt.Errorf("unsupported backup entry %q", archiveName)
	}
	file, info, err := openManaged(path, false)
	if err != nil {
		return err
	}
	defer file.Close()
	if info.Size() > *remaining {
		return errors.New("unpacked backup exceeds 4 MiB")
	}
	*remaining -= info.Size()
	header := &tar.Header{Name: archiveName, Mode: int64(info.Mode().Perm()), Size: info.Size(), ModTime: time.Unix(0, 0), Typeflag: tar.TypeReg}
	if err := writer.WriteHeader(header); err != nil {
		return err
	}
	_, err = io.CopyN(writer, file, info.Size())
	return err
}

func (b Backend) restore(ctx context.Context, encoded string) (map[string]any, error) {
	if len(encoded) > base64.StdEncoding.EncodedLen(maxBackupBytes) {
		return nil, errors.New("restore archive exceeds 4 MiB")
	}
	archive, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("restore archive is not valid base64")
	}
	return b.restoreArchive(ctx, archive)
}

func (b Backend) restoreArchive(ctx context.Context, archive []byte) (map[string]any, error) {
	parsed, err := parseBackup(archive)
	if err != nil {
		return nil, err
	}
	if _, exists := parsed.entries[backupConfigEntry]; !exists {
		return nil, errors.New("restore archive is missing " + backupConfigEntry)
	}
	unlock, err := b.lockMutation()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := b.withStoppedCollector(func(staged *stagedFiles, _ bool) error {
		return b.installBackup(ctx, parsed, staged)
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "sha256": sha256Hex(archive), "config_only": parsed.configOnly}, nil
}

func (b Backend) stopAndWait() error {
	if err := b.runService("stop"); err != nil {
		return err
	}
	// procd sends SIGTERM asynchronously and allows this collector 30 seconds to exit.
	deadline := time.Now().Add(35 * time.Second)
	for serviceRunning(b.Root, "rule-bot-client") {
		if time.Now().After(deadline) {
			return errors.New("collector is still running after stop")
		}
		time.Sleep(250 * time.Millisecond)
	}
	return nil
}

func (b Backend) installBackup(ctx context.Context, parsed parsedBackup, staged *stagedFiles) error {
	if err := b.restoreConfigFiles(parsed, staged); err != nil {
		return err
	}
	settings, err := b.loadValidatedSettings()
	if err != nil {
		return err
	}
	if !parsed.configOnly {
		if err := b.restoreActiveData(settings.Storage, parsed, staged); err != nil {
			return err
		}
	} else if err := staged.trackFirstDelivery(b.Root, settings); err != nil {
		return err
	}
	if !settings.Enabled {
		_, err := b.initializeSettings(settings)
		return err
	}
	for _, name := range []string{"config.json", "openclash.secret", "nikki.secret"} {
		if err := staged.take(rooted(b.Root, "/var/run/rule-bot-client/"+name)); err != nil {
			return err
		}
	}
	return b.startAndConfirm(ctx)
}

func (b Backend) restoreConfigFiles(parsed parsedBackup, staged *stagedFiles) error {
	entries := parsed.entries
	for _, dir := range []string{"/etc/config", "/etc/rule-bot-client"} {
		if err := checkDirectory(b.Root, dir); err != nil {
			return err
		}
	}
	for _, logical := range []string{
		"/etc/rule-bot-client/credentials",
		"/etc/rule-bot-client/certs",
		"/etc/rule-bot-client/data",
	} {
		if parsed.configOnly && logical == "/etc/rule-bot-client/data" {
			continue
		}
		if err := stageOmittedFiles(b.Root, logical, entries, staged); err != nil {
			return err
		}
	}

	entryNames := make([]string, 0, len(entries))
	for name := range entries {
		entryNames = append(entryNames, name)
	}
	slices.Sort(entryNames)
	for _, name := range entryNames {
		entry := entries[name]
		logical := "/" + name
		path := rooted(b.Root, logical)
		preserve := staged.preserve
		if strings.HasPrefix(name, "etc/rule-bot-client/data/") {
			preserve = staged.take
		}
		if err := preserve(path); err != nil {
			return err
		}
		if err := atomicWrite(path, entry.data, entry.mode); err != nil {
			return err
		}
		if entry.mode == 0o640 {
			if err := secureRuntimeReadable(b.Root, logical); err != nil {
				return err
			}
		}
	}

	// initialize creates an absent exclusion file, including on older backups.
	excludePath := rooted(b.Root, "/etc/rule-bot-client/exclude.list")
	if _, err := os.Lstat(excludePath); errors.Is(err, os.ErrNotExist) {
		return staged.take(excludePath)
	}
	return nil
}

func (b Backend) restoreActiveData(storage Storage, parsed parsedBackup, staged *stagedFiles) error {
	dataDir, err := resolveDataDir(b.Root, storage)
	if err != nil {
		return err
	}
	if err := prepareDirectories(b.Root, storage); err != nil {
		return err
	}
	// Legacy persistent backups carry active files inside etc/. External and
	// temporary backups use active-data/. Missing state must stay absent even
	// if the candidate service creates it before failing its health check.
	for _, name := range activeDataNames {
		logical := filepath.ToSlash(filepath.Join(dataDir, name))
		if dataDir == "/etc/rule-bot-client/data" && len(parsed.activeData) == 0 {
			if _, restored := parsed.entries[strings.TrimPrefix(logical, "/")]; restored {
				continue
			}
		}
		path := rooted(b.Root, logical)
		if err := staged.take(path); err != nil {
			return err
		}
		if data, exists := parsed.activeData[name]; exists {
			if err := atomicWrite(path, data, 0o600); err != nil {
				return err
			}
		} else if err := removeManagedFile(path); err != nil {
			return err
		}
	}
	return nil
}

func parseBackup(archive []byte) (parsedBackup, error) {
	result := parsedBackup{
		entries:    map[string]backupEntry{},
		activeData: map[string][]byte{},
	}
	if len(archive) > maxBackupBytes {
		return result, errors.New("archive exceeds 4 MiB")
	}
	compressed := bytes.NewReader(archive)
	gzipReader, err := gzip.NewReader(compressed)
	if err != nil {
		return result, errors.New("archive is not gzip")
	}
	defer gzipReader.Close()
	gzipReader.Multistream(false)
	reader := tar.NewReader(gzipReader)
	total := int64(0)
	seen := map[string]struct{}{}
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return result, err
		}
		name := filepath.ToSlash(filepath.Clean(header.Name))
		if header.Typeflag != tar.TypeReg || name != header.Name || strings.HasPrefix(name, "/") || strings.Contains(name, "../") || (name != configOnlyEntry && !allowedBackupName(name)) {
			return result, fmt.Errorf("unsafe restore entry %q", header.Name)
		}
		if _, exists := seen[name]; exists {
			return result, fmt.Errorf("duplicate restore entry %q", header.Name)
		}
		seen[name] = struct{}{}
		if name == configOnlyEntry {
			if header.Size != 0 {
				return result, errors.New("invalid configuration backup marker")
			}
			result.configOnly = true
			continue
		}
		if header.Size < 0 || header.Size > int64(maxBackupBytes)-total {
			return result, errors.New("unpacked restore exceeds 4 MiB")
		}
		total += header.Size
		data, err := io.ReadAll(io.LimitReader(reader, header.Size+1))
		if err != nil || int64(len(data)) != header.Size {
			return result, errors.New("truncated restore entry")
		}
		if strings.HasPrefix(name, "active-data/") {
			result.activeData[strings.TrimPrefix(name, "active-data/")] = data
			continue
		}
		mode := os.FileMode(0o600)
		if strings.HasPrefix(name, "etc/rule-bot-client/credentials/") || strings.HasPrefix(name, "etc/rule-bot-client/certs/") || name == "etc/rule-bot-client/exclude.list" {
			mode = 0o640
		} else if name == "etc/rule-bot-client/recover.sh" {
			mode = 0o755
		}
		result.entries[name] = backupEntry{data: data, mode: mode}
	}
	if result.configOnly {
		for name := range seen {
			if strings.HasPrefix(name, "active-data/") || strings.HasPrefix(name, "etc/rule-bot-client/data/") {
				return result, errors.New("configuration backup contains data files")
			}
		}
	}
	trailing, err := io.ReadAll(io.LimitReader(gzipReader, maxBackupBytes+1))
	if err != nil {
		return result, err
	}
	if len(trailing) > maxBackupBytes {
		return result, errors.New("unpacked restore exceeds 4 MiB")
	}
	for _, value := range trailing {
		if value != 0 {
			return result, errors.New("archive contains trailing data")
		}
	}
	if err := gzipReader.Close(); err != nil {
		return result, err
	}
	if compressed.Len() != 0 {
		return result, errors.New("archive contains trailing compressed data")
	}
	return result, nil
}

func stageOmittedFiles(root, logical string, entries map[string]backupEntry, staged *stagedFiles) error {
	path := rooted(root, logical)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(path, 0o750); err != nil {
			return err
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("restore target %s is not a real directory", logical)
	}
	prefix := strings.TrimPrefix(filepath.ToSlash(logical), "/") + "/"
	current, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range current {
		if isRollbackDir(entry) {
			continue
		}
		if _, keep := entries[prefix+entry.Name()]; keep {
			continue
		}
		if err := staged.take(filepath.Join(path, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func allowedBackupName(name string) bool {
	if name == backupConfigEntry || name == "etc/rule-bot-client/exclude.list" || name == "etc/rule-bot-client/recover.sh" ||
		strings.HasPrefix(name, "active-data/") && slices.Contains(activeDataNames, strings.TrimPrefix(name, "active-data/")) {
		return true
	}
	for _, prefix := range []string{"etc/rule-bot-client/credentials/", "etc/rule-bot-client/certs/", "etc/rule-bot-client/data/"} {
		if strings.HasPrefix(name, prefix) && !strings.Contains(strings.TrimPrefix(name, prefix), "/") {
			return true
		}
	}
	return false
}

func sha256Hex(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
