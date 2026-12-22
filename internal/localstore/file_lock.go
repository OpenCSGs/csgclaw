package localstore

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

// LockFile takes an exclusive advisory lock. Close the handle to release it.
// The lock file must stay in place, even when its protected file is replaced.
func LockFile(ctx context.Context, path string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	return lockHandle(ctx, file)
}

func lockHandle(ctx context.Context, file *os.File) (*os.File, error) {
	for {
		if err := ctx.Err(); err != nil {
			file.Close()
			return nil, err
		}
		ok, err := tryFileLock(file)
		if err != nil {
			file.Close()
			return nil, err
		}
		if ok {
			return file, nil
		}
		select {
		case <-ctx.Done():
			file.Close()
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}
