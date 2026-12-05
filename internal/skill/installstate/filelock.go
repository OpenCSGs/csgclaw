package installstate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const RecordsLockName = lockFileName + ".lock"

// A waiter polls instead of blocking so a caller with a deadline can give up.
// The lock is held only for a JSON write plus a directory copy, so 25ms is well
// inside the time a holder needs and far below a human noticing a stall.
const recordsLockRetryInterval = 25 * time.Millisecond

// WithFilesLocked serializes file updates in one installed skill tree with CLI
// installs and snapshot readers. The callback must not acquire this lock again.
func WithFilesLocked(skillsRoot string, apply func() error) error {
	lock, err := acquireRecordsLock(skillsRoot, true)
	if err != nil {
		return err
	}
	defer lock.Close()
	return apply()
}

// WithFilesLockedContext is WithFilesLocked, but a caller deadline stops the
// wait. Without this a held OS lock blocks the whole mutation body forever.
func WithFilesLockedContext(ctx context.Context, skillsRoot string, apply func() error) error {
	lock, err := acquireRecordsLockContext(ctx, skillsRoot, true)
	if err != nil {
		return err
	}
	defer lock.Close()
	return apply()
}

// Use a separate, persistent file: the JSON file is atomically replaced on write.
// Never remove the lock file on release; waiters must keep using the same file.
// Closing the handle releases the OS lock, including when the process exits.
func acquireRecordsLock(skillsRoot string, createRoot bool) (*os.File, error) {
	file, err := openRecordsLockFile(skillsRoot, createRoot)
	if err != nil || file == nil {
		return file, err
	}
	if err := lockRecordsFile(file); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("lock skill records: %w", err)
	}
	return file, nil
}

func acquireRecordsLockContext(ctx context.Context, skillsRoot string, createRoot bool) (*os.File, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	file, err := openRecordsLockFile(skillsRoot, createRoot)
	if err != nil || file == nil {
		return file, err
	}
	for {
		err := tryLockRecordsFile(file)
		if err == nil {
			return file, nil
		}
		if !isRecordsLockBusy(err) {
			_ = file.Close()
			return nil, fmt.Errorf("lock skill records: %w", err)
		}
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, fmt.Errorf("skill records lock is held by another process: %w", ctx.Err())
		case <-time.After(recordsLockRetryInterval):
		}
	}
}

func openRecordsLockFile(skillsRoot string, createRoot bool) (*os.File, error) {
	if createRoot {
		if err := os.MkdirAll(skillsRoot, 0o755); err != nil {
			return nil, fmt.Errorf("create skills root: %w", err)
		}
	}
	file, err := os.OpenFile(filepath.Join(skillsRoot, RecordsLockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		if !createRoot && os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("open skill records lock: %w", err)
	}
	return file, nil
}

// errRecordsLockBusy marks a non-blocking attempt that found the lock taken.
var errRecordsLockBusy = errors.New("skill records lock busy")

func isRecordsLockBusy(err error) bool { return errors.Is(err, errRecordsLockBusy) }
