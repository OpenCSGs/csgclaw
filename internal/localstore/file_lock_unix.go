//go:build !windows

package localstore

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// The directory survives state.json replacement and can be locked even on
// read-only stores, where a startup migration may still need to make a backup.
func lockRootState(ctx context.Context, root string) (*os.File, error) {
	dir, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	return lockHandle(ctx, dir)
}

func tryFileLock(file *os.File) (bool, error) {
	err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EINTR) {
		return false, nil
	}
	return err == nil, err
}
