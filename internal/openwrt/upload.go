package openwrt

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
)

var restoreUploadID = regexp.MustCompile(`^[0-9a-f]{16}$`)

func (b Backend) restoreUpload(ctx context.Context, id string) (map[string]any, error) {
	if !restoreUploadID.MatchString(id) {
		return nil, errors.New("invalid restore upload ID")
	}
	path := rooted(b.Root, "/var/run/rule-bot-client/rpc/restore-"+id+".tgz")
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := os.Remove(path); err != nil {
		return nil, err
	}
	archive, err := io.ReadAll(io.LimitReader(file, maxBackupBytes+1))
	if err != nil {
		return nil, err
	}
	if len(archive) > maxBackupBytes {
		return nil, errors.New("restore archive exceeds 4 MiB")
	}
	return b.restoreArchive(ctx, archive)
}
