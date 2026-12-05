//go:build windows

package installstate

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func lockRecordsFile(file *os.File) error {
	var overlapped windows.Overlapped
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &overlapped)
}

// tryLockRecordsFile asks once. A taken lock reports errRecordsLockBusy instead
// of blocking, which is what lets a caller honor its deadline.
func tryLockRecordsFile(file *os.File) error {
	var overlapped windows.Overlapped
	err := windows.LockFileEx(
		windows.Handle(file.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &overlapped,
	)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return errRecordsLockBusy
	}
	return err
}
