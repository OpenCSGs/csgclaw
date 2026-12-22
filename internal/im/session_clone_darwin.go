package im

import (
	"os"

	"golang.org/x/sys/unix"
)

func copySessionFile(src *os.File, name string) (*os.File, bool, error) {
	if err := unix.Fclonefileat(int(src.Fd()), unix.AT_FDCWD, name, 0); err == nil {
		f, err := os.OpenFile(name, os.O_WRONLY, 0)
		if err != nil {
			_ = os.Remove(name)
		}
		return f, true, err
	}
	f, err := newSessionTemp(name)
	return f, false, err
}
