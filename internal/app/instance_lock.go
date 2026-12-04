package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"csgclaw/internal/config"
)

var ErrAlreadyRunning = errors.New("csgclaw application is already running")

type InstanceLock struct {
	root       string
	file       *os.File
	legacyFile *os.File
}

func acquireLockFile(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open application instance lock: %w", err)
	}
	if err := lockInstanceFile(file); err != nil {
		_ = file.Close()
		if isInstanceLockBusy(err) {
			return nil, fmt.Errorf("%w (lock: %s)", ErrAlreadyRunning, path)
		}
		return nil, fmt.Errorf("acquire application instance lock: %w", err)
	}
	if err := file.Truncate(0); err == nil {
		if _, err := file.Seek(0, 0); err == nil {
			_, _ = file.WriteString(strconv.Itoa(os.Getpid()) + "\n")
			_ = file.Sync()
		}
	}
	return file, nil
}

func releaseLockFile(file *os.File) error {
	if file == nil {
		return nil
	}
	unlockErr := unlockInstanceFile(file)
	closeErr := file.Close()
	if unlockErr != nil {
		return fmt.Errorf("release application instance lock: %w", unlockErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close application instance lock: %w", closeErr)
	}
	return nil
}

func AcquireInstanceLock() (*InstanceLock, error) {
	root, err := config.DefaultDir()
	if err != nil {
		return nil, err
	}
	// Keep the primary lock file outside root so outdated-store resets can
	// rename root atomically without releasing startup serialization, and also
	// hold the legacy <root>/runtime.lock for mutual exclusion with older binaries.
	parent := filepath.Dir(root)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, fmt.Errorf("create application lock directory: %w", err)
	}
	outer, err := acquireLockFile(root + ".lock")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		_ = releaseLockFile(outer)
		return nil, fmt.Errorf("create application directory: %w", err)
	}
	legacy, err := acquireLockFile(filepath.Join(root, "runtime.lock"))
	if err != nil {
		_ = releaseLockFile(outer)
		return nil, err
	}
	return &InstanceLock{root: root, file: outer, legacyFile: legacy}, nil
}

// RunWithRootUnlocked temporarily releases the legacy <root>/runtime.lock handle
// while keeping the outer <root>.lock held so callers can atomically rename root
// on Windows without losing startup serialization.
func (l *InstanceLock) RunWithRootUnlocked(fn func() error) error {
	if l == nil {
		return fn()
	}
	if l.legacyFile != nil {
		legacy := l.legacyFile
		l.legacyFile = nil
		if err := releaseLockFile(legacy); err != nil {
			return err
		}
	}
	runErr := fn()
	if runErr != nil {
		return runErr
	}
	if err := os.MkdirAll(l.root, 0o700); err != nil {
		return fmt.Errorf("create application directory: %w", err)
	}
	legacy, err := acquireLockFile(filepath.Join(l.root, "runtime.lock"))
	if err != nil {
		return err
	}
	l.legacyFile = legacy
	return nil
}

func (l *InstanceLock) Release() error {
	if l == nil {
		return nil
	}
	legacy := l.legacyFile
	l.legacyFile = nil
	file := l.file
	l.file = nil
	return errors.Join(releaseLockFile(legacy), releaseLockFile(file))
}
