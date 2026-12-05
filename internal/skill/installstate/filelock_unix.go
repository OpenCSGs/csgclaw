//go:build !windows

package installstate

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func lockRecordsFile(file *os.File) error {
	for {
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// tryLockRecordsFile asks once. A taken lock reports errRecordsLockBusy instead
// of blocking, which is what lets a caller honor its deadline.
func tryLockRecordsFile(file *os.File) error {
	for {
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		switch {
		case errors.Is(err, unix.EINTR):
			continue
		case errors.Is(err, unix.EWOULDBLOCK), errors.Is(err, unix.EAGAIN):
			return errRecordsLockBusy
		default:
			return err
		}
	}
}
