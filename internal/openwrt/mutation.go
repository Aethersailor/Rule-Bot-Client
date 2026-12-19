package openwrt

import "errors"

var (
	ErrConfigConflict = errors.New("configuration changed, reload before saving")
	ErrStorageChanged = errors.New("storage or results changed, reload the list and confirm again")
	ErrBusy           = errors.New("another management operation is in progress")
)

// All management processes use the same lock. The procd callbacks initialize
// and generate are children of these operations and must not acquire it again.
func (b Backend) lockMutation() (func(), error) {
	path := rooted(b.Root, "/var/run/rule-bot-client/management.lock")
	if err := ensureRuntimeBase(b.Root); err != nil {
		return nil, err
	}
	return lockFile(path)
}

func ErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrBusy):
		return "busy"
	case errors.Is(err, ErrConfigConflict):
		return "config_conflict"
	case errors.Is(err, ErrStorageChanged):
		return "storage_changed"
	default:
		return "backend_request_failed"
	}
}
