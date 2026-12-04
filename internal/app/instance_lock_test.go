package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"csgclaw/internal/localstore"
)

func TestAcquireInstanceLockStaysHeldAcrossOutdatedStoreReset(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	root := filepath.Join(home, ".csgclaw")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "models.json"), []byte(`{"default":"openai"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	lock, err := AcquireInstanceLock()
	if err != nil {
		t.Fatalf("AcquireInstanceLock() error = %v", err)
	}
	defer func() {
		if lock != nil {
			_ = lock.Release()
		}
	}()

	if _, err := AcquireInstanceLock(); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second AcquireInstanceLock() before reset = %v, want ErrAlreadyRunning", err)
	}

	var notice *localstore.OutdatedDataNotice
	if err := lock.RunWithRootUnlocked(func() error {
		// Outer lock must remain held while root is unlocked for rename.
		if _, err := AcquireInstanceLock(); !errors.Is(err, ErrAlreadyRunning) {
			t.Fatalf("second AcquireInstanceLock() during reset = %v, want ErrAlreadyRunning", err)
		}
		var resetErr error
		notice, resetErr = localstore.ResetOutdatedStore(root, nil)
		return resetErr
	}); err != nil {
		t.Fatalf("RunWithRootUnlocked(ResetOutdatedStore) error = %v", err)
	}
	if notice == nil || notice.BackupPath != root+"_outdated" {
		t.Fatalf("ResetOutdatedStore() notice = %+v, want backup %q", notice, root+"_outdated")
	}

	// Both the outer lock and re-acquired legacy runtime.lock must stay held after reset.
	if _, err := AcquireInstanceLock(); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second AcquireInstanceLock() after reset = %v, want ErrAlreadyRunning", err)
	}
	if _, err := acquireLockFile(filepath.Join(root, "runtime.lock")); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("legacy runtime.lock after reset = %v, want ErrAlreadyRunning", err)
	}

	if err := lock.Release(); err != nil {
		t.Fatalf("Release() error = %v", err)
	}
	lock = nil

	reacquired, err := AcquireInstanceLock()
	if err != nil {
		t.Fatalf("AcquireInstanceLock() after Release() error = %v", err)
	}
	if err := reacquired.Release(); err != nil {
		t.Fatalf("reacquired.Release() error = %v", err)
	}
}

func TestAcquireInstanceLockRejectsWhenLegacyRuntimeLockIsHeld(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	root := filepath.Join(home, ".csgclaw")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy, err := acquireLockFile(filepath.Join(root, "runtime.lock"))
	if err != nil {
		t.Fatalf("acquire legacy runtime.lock error = %v", err)
	}
	defer func() {
		if legacy != nil {
			_ = releaseLockFile(legacy)
		}
	}()

	if _, err := AcquireInstanceLock(); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("AcquireInstanceLock() while legacy lock held = %v, want ErrAlreadyRunning", err)
	}

	// Releasing the legacy lock must allow AcquireInstanceLock to succeed (proving outer lock was not leaked).
	if err := releaseLockFile(legacy); err != nil {
		t.Fatalf("release legacy runtime.lock error = %v", err)
	}
	legacy = nil

	lock, err := AcquireInstanceLock()
	if err != nil {
		t.Fatalf("AcquireInstanceLock() after legacy release error = %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("lock.Release() error = %v", err)
	}
}
