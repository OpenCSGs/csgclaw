//go:build !windows

package driveworkspace

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func prepareExistingPoint(point string, info os.FileInfo) error {
	if !info.IsDir() {
		return errors.New("mount point must be an empty directory")
	}
	if mounted, err := alreadyMounted(point); err != nil {
		return err
	} else if mounted {
		return errors.New("mount point is already in use")
	}
	entries, err := os.ReadDir(point)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("choose an empty mount directory")
	}
	return nil
}

func alreadyMounted(point string) (bool, error) {
	var here, parent unix.Stat_t
	if err := unix.Stat(point, &here); err != nil {
		return false, err
	}
	if err := unix.Stat(filepath.Dir(point), &parent); err != nil {
		return false, err
	}
	return here.Dev != parent.Dev, nil
}
