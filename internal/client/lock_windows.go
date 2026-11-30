package client

import (
	"os"
	"syscall"
)

func openLockedOutput(path string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// Keep reads available to the sender and exports while denying other writers.
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open exclusively for writing", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}
