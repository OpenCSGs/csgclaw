//go:build !linux && !darwin

package im

import "os"

func copySessionFile(_ *os.File, name string) (*os.File, bool, error) {
	f, err := newSessionTemp(name)
	return f, false, err
}
