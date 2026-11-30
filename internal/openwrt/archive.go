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
}

const backupConfigEntry = "etc/config/rule_bot_client"

func (b Backend) backup() (map[string]any, error) {
	if _, err := os.Stat(rooted(b.Root, "/"+backupConfigEntry)); err != nil {
		return nil, err
	}
	archive, err := b.createBackup()
	if err != nil {
		return nil, err
	}
	if base64.StdEncoding.EncodedLen(len(archive))+len(`{"archive":""}`) > maxRPCRequestBytes {
		return nil, errors.New("encoded backup exceeds the 4 MiB restore request limit")
	}
	return map[string]any{
		"filename": "rule-bot-client-backup-" + time.Now().UTC().Format("20060102T150405Z") + ".tar.gz",
		"sha256":   sha256Hex(archive), "size": len(archive), "archive": base64.StdEncoding.EncodeToString(archive),
	}, nil
}

func (b Backend) createBackup() ([]byte, error) {
	var buffer bytes.Buffer
	gzipWriter, _ := gzip.NewWriterLevel(&buffer, gzip.BestCompression)
	tarWriter := tar.NewWriter(gzipWriter)
	remaining := int64(maxBackupBytes)
	paths := []string{
		"/" + backupConfigEntry, "/etc/rule-bot-client/credentials", "/etc/rule-bot-client/certs",
		"/etc/rule-bot-client/exclude.list", "/etc/rule-bot-client/data", "/etc/rule-bot-client/recover.sh",
	}
	for _, logical := range paths {
		if err := addBackupPath(tarWriter, b.Root, logical, strings.TrimPrefix(filepath.ToSlash(logical), "/"), &remaining); err != nil {
			return nil, err
		}
	}
	settings, err := LoadSettings(b.Root)
	if err != nil {
		return nil, err
	}
	dataDir, err := resolveDataDir(b.Root, settings.Storage)
	if err != nil {
		return nil, err
	}
	if dataDir != "/etc/rule-bot-client/data" {
		for _, name := range []string{"domains.txt", "rulebot-state.json"} {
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
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, entry := range entries {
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
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return err
	}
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
	parsed, err := parseBackup(archive)
	if err != nil {
		return nil, err
	}
	if _, exists := parsed.entries[backupConfigEntry]; !exists {
		return nil, errors.New("restore archive is missing " + backupConfigEntry)
	}
	original, err := b.rollbackSnapshot()
	if err != nil {
		return nil, err
	}
	wasRunning := serviceRunning(b.Root, "rule-bot-client")
	if err := b.stopForRestore(); err != nil {
		return nil, err
	}
	if wasRunning {
		// Shutdown flushes accepted domains and can advance the sender checkpoint.
		original, err = b.rollbackSnapshot()
		if err != nil {
			return nil, errors.Join(err, b.runService("start"))
		}
	}
	if err := b.installBackup(ctx, parsed); err != nil {
		if rollbackErr := b.rollbackRestore(original, wasRunning); rollbackErr != nil {
			return nil, errors.Join(err, fmt.Errorf("restore rollback failed: %w", rollbackErr))
		}
		return nil, err
	}
	return map[string]any{"ok": true, "sha256": sha256Hex(archive)}, nil
}

func (b Backend) rollbackSnapshot() (parsedBackup, error) {
	archive, err := b.createBackup()
	if err != nil {
		return parsedBackup{}, fmt.Errorf("create rollback backup: %w", err)
	}
	parsed, err := parseBackup(archive)
	if err != nil {
		return parsedBackup{}, fmt.Errorf("validate rollback backup: %w", err)
	}
	return parsed, nil
}

func (b Backend) stopForRestore() error {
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

func (b Backend) installBackup(ctx context.Context, parsed parsedBackup) error {
	if err := b.applyParsedBackup(parsed); err != nil {
		return err
	}
	if _, err := b.initialize(); err != nil {
		return err
	}
	settings, err := LoadSettings(b.Root)
	if err != nil || !settings.Enabled {
		return err
	}
	if _, err := b.generate(ctx); err != nil {
		return err
	}
	startedAfter := time.Now()
	if err := b.runService("start"); err != nil {
		return err
	}
	return b.confirmHealthy(startedAfter)
}

func (b Backend) rollbackRestore(original parsedBackup, wasRunning bool) error {
	if err := b.stopForRestore(); err != nil {
		return err
	}
	_, hadConfig := original.entries[backupConfigEntry]
	if !hadConfig {
		if err := removeManagedFile(rooted(b.Root, "/"+backupConfigEntry)); err != nil {
			return err
		}
	}
	if err := b.applyParsedBackup(original); err != nil {
		return err
	}
	if hadConfig {
		if _, err := b.generate(context.Background()); err != nil {
			return err
		}
	}
	if wasRunning {
		return b.runService("start")
	}
	return nil
}

func (b Backend) applyParsedBackup(parsed parsedBackup) error {
	for _, logical := range []string{
		"/etc/rule-bot-client/credentials",
		"/etc/rule-bot-client/certs",
		"/etc/rule-bot-client/data",
	} {
		if err := reconcileBackupDirectory(b.Root, logical, parsed.entries); err != nil {
			return err
		}
	}

	entryNames := make([]string, 0, len(parsed.entries))
	for name := range parsed.entries {
		entryNames = append(entryNames, name)
	}
	slices.Sort(entryNames)
	for _, name := range entryNames {
		entry := parsed.entries[name]
		logical := "/" + name
		if err := atomicWrite(rooted(b.Root, logical), entry.data, entry.mode); err != nil {
			return err
		}
		if entry.mode == 0o640 {
			if err := secureRuntimeReadable(b.Root, logical); err != nil {
				return err
			}
		}
	}

	settings, err := LoadSettings(b.Root)
	if err != nil {
		return err
	}
	dataDir, err := resolveDataDir(b.Root, settings.Storage)
	if err != nil {
		return err
	}
	if dataDir != "/etc/rule-bot-client/data" || len(parsed.activeData) != 0 {
		if err := reconcileActiveData(b.Root, dataDir, parsed.activeData); err != nil {
			return err
		}
	}
	if err := secureCredentialDirectories(b.Root); err != nil {
		return err
	}
	if err := secureCredentialFiles(b.Root); err != nil {
		return err
	}
	return secureRuntimeData(b.Root, settings.Storage)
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
		if header.Typeflag != tar.TypeReg || strings.HasPrefix(name, "/") || strings.Contains(name, "../") || !allowedBackupName(name) {
			return result, fmt.Errorf("unsafe restore entry %q", header.Name)
		}
		if _, exists := seen[name]; exists {
			return result, fmt.Errorf("duplicate restore entry %q", header.Name)
		}
		seen[name] = struct{}{}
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

func reconcileBackupDirectory(root, logical string, entries map[string]backupEntry) error {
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
	wanted := map[string]struct{}{}
	for name := range entries {
		if strings.HasPrefix(name, prefix) {
			wanted[strings.TrimPrefix(name, prefix)] = struct{}{}
		}
	}
	current, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range current {
		if _, keep := wanted[entry.Name()]; keep {
			continue
		}
		if err := os.Remove(filepath.Join(path, entry.Name())); err != nil {
			return fmt.Errorf("remove stale restored path %s: %w", filepath.ToSlash(filepath.Join(logical, entry.Name())), err)
		}
	}
	return nil
}

func reconcileActiveData(root, dataDir string, activeData map[string][]byte) error {
	for _, name := range []string{"domains.txt", "rulebot-state.json"} {
		logical := filepath.ToSlash(filepath.Join(dataDir, name))
		data, exists := activeData[name]
		if exists {
			if err := atomicWrite(rooted(root, logical), data, 0o600); err != nil {
				return err
			}
			continue
		}
		if err := os.Remove(rooted(root, logical)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove stale active data %s: %w", logical, err)
		}
	}
	return nil
}

func allowedBackupName(name string) bool {
	if name == backupConfigEntry || name == "etc/rule-bot-client/exclude.list" || name == "etc/rule-bot-client/recover.sh" ||
		name == "active-data/domains.txt" || name == "active-data/rulebot-state.json" {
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
