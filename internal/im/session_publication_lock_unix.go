//go:build !windows

package im

import (
	"errors"
	"log/slog"
	"os"

	"golang.org/x/sys/unix"
)

const sessionNonblockingRead = unix.O_NONBLOCK

func lockSessionPublications(f *os.File, exclusive bool) error {
	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	for {
		err := unix.Flock(int(f.Fd()), mode)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// Directory sync orders rename before collection of replaced blobs. Some mounted
// volumes do not support directory fsync. Keep the previous blob on unexpected
// errors after a committed rename.
func syncSessionDir(dir string, full bool) bool {
	f, err := os.Open(dir)
	if err == nil {
		defer f.Close()
		// The temporary file already received a full data sync. For an
		// ordinary rename only the directory metadata needs fsync. Use a
		// full device flush before retiring the prior blob or linking a new one.
		if full {
			err = f.Sync()
		} else {
			for {
				err = unix.Fsync(int(f.Fd()))
				if !errors.Is(err, unix.EINTR) {
					break
				}
			}
		}
	}
	if err == nil || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) {
		return true
	}
	slog.Warn("sync IM session directory", "error", err)
	return false
}
