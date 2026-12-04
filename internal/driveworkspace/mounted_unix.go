//go:build !windows

package driveworkspace

import (
	"path/filepath"

	"golang.org/x/sys/unix"
)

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
