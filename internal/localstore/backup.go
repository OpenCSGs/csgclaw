package localstore

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const runtimeLockFileName = "runtime.lock"

// Lock files must stay at their original paths across backups and resets.
func isStoreLock(name string) bool {
	switch strings.ToLower(name) {
	case runtimeLockFileName, RootStateFileName + ".lock", RootStateFileName + ".auth.lock", RootStateFileName + ".refresh.lock":
		return true
	}
	return false
}

func nextBackupPath(root string, now time.Time) (string, error) {
	date := now.Format("20060102")
	parent := filepath.Dir(root)
	base := filepath.Base(root)
	for i := 1; i < 1000; i++ {
		path := filepath.Join(parent, fmt.Sprintf("%s_backup_%s_%03d", base, date, i))
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return path, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("no backup index available for %s", date)
}

// CreateSiblingBackup copies root to the next timestamped sibling backup path.
func CreateSiblingBackup(root string, now time.Time, ignoreErrors ...func(string) bool) (string, error) {
	root = filepath.Clean(strings.TrimSpace(root))
	if root == "" {
		return "", fmt.Errorf("root is required")
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", fmt.Errorf("stat store root: %w", err)
	}
	backupPath, err := nextBackupPath(root, now)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		// Reserve this name exclusively so failure cleanup cannot remove a
		// backup created concurrently by another process.
		if err := os.Mkdir(backupPath, 0o700); err != nil {
			return "", err
		}
		err = copyDir(root, backupPath, ignoreErrors...)
	} else {
		// A linked config must be a snapshot of its contents, not another
		// symlink that changes alongside the live configuration.
		if readErr, writeErr := copyFile(root, backupPath, info.Mode().Perm()); readErr != nil || writeErr != nil {
			return "", errors.Join(readErr, writeErr)
		}
	}
	if err != nil {
		// A partial copy is not a usable backup. Leaving it behind also makes
		// every retry allocate another full-looking sibling directory.
		return "", errors.Join(err, os.RemoveAll(backupPath))
	}
	return backupPath, nil
}

func copyDir(src, dst string, ignoreErrors ...func(string) bool) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		rel, relErr := filepath.Rel(src, path)
		if relErr != nil {
			return relErr
		}
		if isStoreLock(rel) || isDSHProfileDependencies(rel) || isBoxLiteExtractedImages(rel) {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if err != nil {
			return handleBackupEntryError(rel, d, err, ignoreErrors)
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return handleBackupEntryError(rel, d, err, ignoreErrors)
		}
		if d.IsDir() {
			// Populate and clean up copies even when source directories are
			// read-only; source access checks still apply while reading them.
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(path)
			if err != nil {
				return handleBackupEntryError(rel, d, err, ignoreErrors)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := createBackupSymlink(info, linkTarget, target); err != nil {
				return err
			}
			return nil
		}
		readErr, writeErr := copyFile(path, target, info.Mode().Perm())
		if writeErr != nil {
			return errors.Join(readErr, writeErr)
		}
		if readErr != nil {
			return handleBackupEntryError(rel, d, readErr, ignoreErrors)
		}
		return nil
	})
}

func ignoreBackupError(rel string, predicates []func(string) bool) bool {
	for _, predicate := range predicates {
		if predicate != nil && predicate(rel) {
			return true
		}
	}
	return false
}

func handleBackupEntryError(rel string, d fs.DirEntry, err error, ignoreErrors []func(string) bool) error {
	if !ignoreBackupError(rel, ignoreErrors) {
		return err
	}
	if d != nil && d.IsDir() {
		return filepath.SkipDir
	}
	return nil
}

// DSH regenerates this shared dependency mirror on launch. Exclude it from
// backups while preserving profile-local packages and settings.
func isDSHProfileDependencies(rel string) bool {
	parts := strings.SplitN(filepath.ToSlash(rel), "/", 7)
	return len(parts) >= 6 && parts[0] == "agents" && parts[2] == ".dsh" &&
		parts[3] == "home" && parts[4] == "profiles" && parts[5] == "node_modules"
}

// BoxLite extracts OCI image layers into this cache directory and can
// regenerate it. Exclude it from backups to avoid walking gigabytes of unpacked
// layers and failing on 0000-mode overlay whiteout files (.wh.*).
func isBoxLiteExtractedImages(rel string) bool {
	parts := strings.SplitN(filepath.ToSlash(rel), "/", 6)
	return len(parts) >= 5 && parts[0] == "agents" && (parts[2] == "boxlite" || parts[2] == ".boxlite") &&
		parts[3] == "images" && parts[4] == "extracted"
}

// Keep read errors identifiable when io.Copy reports a failure.
type backupReadError struct{ error }

type backupReader struct{ io.Reader }

func (r backupReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && err != io.EOF {
		return n, backupReadError{err}
	}
	return n, err
}

func copyFile(src, dst string, mode fs.FileMode) (readErr, writeErr error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, err
	}
	in, err := os.Open(src)
	if err != nil {
		return err, nil
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return nil, err
	}
	_, copyErr := io.Copy(out, backupReader{in})
	if sourceErr, ok := copyErr.(backupReadError); ok {
		readErr = sourceErr.error
		copyErr = nil
	}
	writeErr = errors.Join(copyErr, out.Close())
	if readErr != nil || writeErr != nil {
		writeErr = errors.Join(writeErr, os.Remove(dst))
	}
	return readErr, writeErr
}
