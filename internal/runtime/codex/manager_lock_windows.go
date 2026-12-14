//go:build windows

package codex

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

const managerLockBusy = windows.ERROR_LOCK_VIOLATION

func lockManagerFile(file *os.File) error {
	var overlapped windows.Overlapped
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped)
}

func syncManagerDirectory(path string) error {
	return nil
}

func managerLockUnsupported(err error) bool {
	return errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION)
}
