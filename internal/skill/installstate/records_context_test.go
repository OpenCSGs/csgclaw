package installstate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The records lock is cross-process. Before this deadline existed, a held lock
// blocked the whole mutation body (and the in-process mutex behind it) forever,
// which is one way the settings page stayed on "正在保存...".
func TestUpdateContextGivesUpWhenRecordsLockIsHeld(t *testing.T) {
	root := t.TempDir()
	holder, err := os.OpenFile(filepath.Join(root, RecordsLockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open holder: %v", err)
	}
	defer holder.Close()
	if err := tryLockRecordsFile(holder); err != nil {
		t.Fatalf("hold records lock: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	started := time.Now()
	err = UpdateContext(ctx, root, "demo", nil, func() error {
		t.Fatal("apply must not run while the lock is held")
		return nil
	})
	elapsed := time.Since(started)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("UpdateContext() error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("UpdateContext() took %v, want it to stop near the 100ms deadline", elapsed)
	}
}

func TestUpdateContextAppliesWhenLockIsFree(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	applied := false
	if err := UpdateContext(ctx, root, "demo", nil, func() error {
		applied = true
		return nil
	}); err != nil {
		t.Fatalf("UpdateContext() error = %v", err)
	}
	if !applied {
		t.Fatal("apply did not run with a free lock")
	}
}
