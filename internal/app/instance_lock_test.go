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

	notice, err := localstore.ResetOutdatedStore(root, nil)
	if err != nil {
		t.Fatalf("ResetOutdatedStore() error = %v", err)
	}
	if notice == nil || notice.BackupPath != root+"_outdated" {
		t.Fatalf("ResetOutdatedStore() notice = %+v, want backup %q", notice, root+"_outdated")
	}
	if _, err := os.Stat(filepath.Join(root+"_outdated", "models.json")); err != nil {
		t.Fatalf("expected models.json in outdated backup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root+"_outdated", "runtime.lock")); !os.IsNotExist(err) {
		t.Fatalf("runtime.lock should stay in root, not backup; err=%v", err)
	}

	// The exact same <root>/runtime.lock must remain held without ever being released.
	if _, err := AcquireInstanceLock(); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second AcquireInstanceLock() after reset = %v, want ErrAlreadyRunning", err)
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
