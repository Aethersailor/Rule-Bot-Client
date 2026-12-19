package openwrt

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The output is append-only. Keep cursors valid across appends, but reject
// them after replacement or a change of storage, filter or result position.
func storageID(path string) (string, error) {
	id := path
	for _, p := range []string{filepath.Dir(path), path} {
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			id += ":missing"
			continue
		}
		if err != nil {
			return "", err
		}
		if (p == path && !info.Mode().IsRegular()) || (p != path && !info.IsDir()) {
			return "", errors.New("invalid output storage")
		}
		id += ":" + fileIdentity(info)
	}
	return sha256Hex([]byte(id))[:32], nil
}

func pageCursor(storage, query string, offset int, pos int64) string {
	value := fmt.Sprintf("%s:%d:%d:%s", storage, offset, pos, query)
	return strconv.FormatInt(pos, 10) + "." + sha256Hex([]byte(value))[:24]
}

func (b Backend) domains(query string, offset, limit int, cursor string) (map[string]any, error) {
	if len(query) > 128 || strings.ContainsAny(query, "\r\n\x00") || offset < 0 || len(cursor) > 48 {
		return nil, errors.New("invalid domain query")
	}
	if limit == 0 {
		limit = 100
	}
	if limit < 1 || limit > 500 {
		return nil, errors.New("limit must be between 1 and 500")
	}
	path, err := b.outputPath()
	if err != nil {
		return nil, err
	}
	id, err := storageID(path)
	if err != nil {
		return nil, err
	}
	query = strings.ToLower(query)
	items := make([]string, 0, limit)
	result := map[string]any{"path": path, "storage_id": id, "items": items, "offset": offset, "more": false, "matches": 0, "next_offset": offset}
	// Legacy consumers expect a total. New views request an exact count only on demand.
	countAll := cursor == "" || cursor == "total"
	var pos int64
	matched := 0
	if !countAll && cursor != "start" {
		raw, _, _ := strings.Cut(cursor, ".")
		pos, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || pos <= 0 || cursor != pageCursor(id, query, offset, pos) {
			return nil, ErrStorageChanged
		}
		matched = offset
	}
	file, _, err := openManaged(path, false)
	if errors.Is(err, os.ErrNotExist) && pos == 0 {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if pos > 0 {
		var last [1]byte
		if _, err = file.ReadAt(last[:], pos-1); err != nil || last[0] != '\n' {
			return nil, ErrStorageChanged
		}
		if _, err = file.Seek(pos, io.SeekStart); err != nil {
			return nil, err
		}
	}
	reader := bufio.NewReaderSize(file, 4096)
	needle := []byte(query)
	var next int64
	more := false
	for {
		line, readErr := reader.ReadSlice('\n')
		if readErr != nil && readErr != io.EOF {
			return nil, readErr
		}
		pos += int64(len(line))
		if len(line) > 0 {
			value := bytes.TrimRight(line, "\r\n")
			if query == "" || bytes.Contains(value, needle) || strings.Contains(strings.ToLower(string(value)), query) {
				if matched >= offset {
					if len(items) < limit {
						items = append(items, string(value))
						next = pos
					} else {
						more = true
						if !countAll {
							break
						}
					}
				}
				matched++
			}
		}
		if readErr == io.EOF {
			break
		}
	}
	result["items"] = items
	result["next_offset"] = offset + len(items)
	result["more"] = more
	if more {
		result["next_cursor"] = pageCursor(id, query, offset+len(items), next)
	}
	if !more || countAll {
		result["matches"] = matched
	} else {
		delete(result, "matches")
	}
	return result, nil
}

// Stream a bounded snapshot directly through cgi-exec without wrapping the
// complete domain list in JSON or exposing arbitrary paths to LuCI.
func (b Backend) ExportDomainsTo(w io.Writer) error {
	path, err := b.outputPath()
	if err != nil {
		return err
	}
	if _, err = storageID(path); err != nil {
		return err
	}
	f, info, err := openManaged(path, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.CopyN(w, f, info.Size())
	return err
}

func (b Backend) exportDomains() (map[string]any, error) {
	path, err := b.outputPath()
	if err != nil {
		return nil, err
	}
	file, _, err := openManaged(path, false)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{"filename": "rule-bot-client-domains.txt", "content": ""}, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxDomainExportSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxDomainExportSize {
		return nil, errors.New("domain export exceeds 4 MiB")
	}
	return map[string]any{"filename": "rule-bot-client-domains.txt", "content": string(data)}, nil
}

func (b Backend) outputPath() (string, error) {
	settings, err := LoadSettings(b.Root)
	if err != nil {
		return "", err
	}
	dataDir, err := resolveDataDir(b.Root, settings.Storage)
	if err != nil {
		return "", err
	}
	return rooted(b.Root, filepath.ToSlash(filepath.Join(dataDir, "domains.txt"))), nil
}

func (b Backend) clear(expected string) (map[string]any, error) {
	unlock, err := b.lockMutation()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if expected == "" {
		return nil, ErrStorageChanged
	}
	settings, err := LoadSettings(b.Root)
	if err != nil {
		return nil, err
	}
	dataDir, err := resolveDataDir(b.Root, settings.Storage)
	if err != nil {
		return nil, err
	}
	output := filepath.ToSlash(filepath.Join(dataDir, "domains.txt"))
	current, err := storageID(rooted(b.Root, output))
	if err != nil {
		return nil, err
	}
	if current != expected {
		return nil, ErrStorageChanged
	}
	if err := b.withStoppedCollector(func(staged *stagedFiles, wasRunning bool) error {
		if err := prepareDirectories(b.Root, settings.Storage); err != nil {
			return err
		}
		for _, name := range activeDataNames {
			if err := staged.take(rooted(b.Root, filepath.ToSlash(filepath.Join(dataDir, name)))); err != nil {
				return err
			}
		}
		if err := atomicWrite(rooted(b.Root, output), nil, 0o600); err != nil {
			return err
		}
		if err := secureRuntimeWritable(b.Root, output); err != nil {
			return err
		}
		if wasRunning {
			return b.startAndConfirm(context.Background())
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "output_and_rulebot_state_cleared": true}, nil
}
