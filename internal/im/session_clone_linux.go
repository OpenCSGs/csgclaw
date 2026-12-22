package im

import (
	"os"

	"golang.org/x/sys/unix"
)

func copySessionFile(src *os.File, name string) (*os.File, bool, error) {
	f, err := newSessionTemp(name)
	if err != nil {
		return nil, false, err
	}
	return f, unix.IoctlFileClone(int(f.Fd()), int(src.Fd())) == nil, nil
}
